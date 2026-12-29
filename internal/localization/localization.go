// Package localization provides internationalized message bundles for the bot.
package localization

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/lus/fluent.go/fluent"
	"golang.org/x/text/language"

	"github.com/ruizlenato/smudgelord/internal/database"
)

const defaultLanguage = "en_US"

var (
	LangBundles      = make(map[string]*fluent.Bundle)
	langBundlesMutex sync.RWMutex
	loadedLocales    []string
	localesMutex     sync.Mutex

	langCacheMu   sync.RWMutex
	langCacheDB   *sql.DB
	chatLangCache = make(map[int64]string)
	userLangCache = make(map[int64]string)
)

func getCachedLanguage(chatID int64, isGroup bool) (string, bool) {
	langCacheMu.RLock()
	if langCacheDB != database.DB {
		langCacheMu.RUnlock()
		return "", false
	}
	var lang string
	var ok bool
	if isGroup {
		lang, ok = chatLangCache[chatID]
	} else {
		lang, ok = userLangCache[chatID]
	}
	langCacheMu.RUnlock()
	return lang, ok
}

func SetCachedLanguage(chatID int64, isGroup bool, lang string) {
	langCacheMu.Lock()
	if langCacheDB != database.DB {
		clear(chatLangCache)
		clear(userLangCache)
		langCacheDB = database.DB
	}
	if isGroup {
		chatLangCache[chatID] = lang
	} else {
		userLangCache[chatID] = lang
	}
	langCacheMu.Unlock()
}

func LoadLanguages() error {
	dir := "internal/localization/locales"
	var wg sync.WaitGroup

	localesMutex.Lock()
	loadedLocales = nil
	localesMutex.Unlock()

	langBundlesMutex.Lock()
	clear(LangBundles)
	langBundlesMutex.Unlock()

	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return fmt.Errorf("error walking through directory: %w", err)
		}

		if !info.IsDir() && filepath.Ext(path) == ".ftl" {
			wg.Add(1)
			go processLanguageFile(path, &wg)
		}
		return nil
	})

	wg.Wait()

	localesMutex.Lock()
	database.AvailableLocales = make([]string, len(loadedLocales))
	copy(database.AvailableLocales, loadedLocales)
	localesMutex.Unlock()

	return err
}

func processLanguageFile(path string, wg *sync.WaitGroup) {
	defer wg.Done()

	langCode := filepath.Base(path[:len(path)-len(filepath.Ext(path))])
	data, err := os.ReadFile(path)
	if err != nil {
		slog.Error("Couldn't read language file", "Path", path, "Error", err.Error())
		return
	}

	resource, parseErrors := fluent.NewResource(string(data))
	if len(parseErrors) > 0 {
		slog.Error("Couldn't parse language file", "Path", path, "Errors", parseErrors)
		return
	}

	langBundle := fluent.NewBundle(language.MustParse(langCode))
	if errs := langBundle.AddResource(resource); len(errs) > 0 {
		slog.Error("Couldn't add resource to language bundle", "LangCode", langCode, "Errors", errs)
		return
	}

	langBundlesMutex.Lock()
	LangBundles[langCode] = langBundle
	langBundlesMutex.Unlock()

	localesMutex.Lock()
	loadedLocales = append(loadedLocales, langCode)
	localesMutex.Unlock()
}

func createFormatContext(args map[string]any) *fluent.FormatContext {
	return fluent.WithVariables(args)
}

func GetChatLanguage(update *gotgbot.Update) (string, error) {
	var chatID int64
	var chatType string

	switch {
	case update.Message != nil:
		chatID = update.Message.Chat.Id
		chatType = update.Message.Chat.Type
	case update.CallbackQuery != nil:
		if update.CallbackQuery.Message != nil {
			chat := update.CallbackQuery.Message.GetChat()
			chatID = chat.Id
			chatType = chat.Type
		} else {
			chatID = update.CallbackQuery.From.Id
			chatType = gotgbot.ChatTypePrivate
		}
	case update.InlineQuery != nil:
		chatID = update.InlineQuery.From.Id
		chatType = gotgbot.ChatTypePrivate
	case update.ChosenInlineResult != nil:
		chatID = update.ChosenInlineResult.From.Id
		chatType = gotgbot.ChatTypePrivate
	default:
		return "", errors.New("invalid update")
	}

	isGroup := chatType == gotgbot.ChatTypeGroup || chatType == gotgbot.ChatTypeSupergroup
	if lang, ok := getCachedLanguage(chatID, isGroup); ok {
		return lang, nil
	}

	var query string
	if isGroup {
		query = "SELECT language FROM chats WHERE id = ?;"
	} else {
		query = "SELECT language FROM users WHERE id = ?;"
	}

	row := database.DB.QueryRow(query, chatID)
	var language string
	if err := row.Scan(&language); err != nil {
		return "", fmt.Errorf("failed to get language for chat ID %d: %w", chatID, err)
	}

	SetCachedLanguage(chatID, isGroup, language)
	return language, nil
}

func Get(ctx *ext.Context) func(string, ...map[string]any) string {
	lang, err := GetChatLanguage(ctx.Update)
	if err != nil {
		slog.Error(err.Error())
		lang = defaultLanguage
	}

	return BundleFor(lang)
}

func GetForUser(userID int64) func(string, ...map[string]any) string {
	if lang, ok := getCachedLanguage(userID, false); ok {
		return BundleFor(lang)
	}

	var lang string
	err := database.DB.QueryRow("SELECT language FROM users WHERE id = ?", userID).Scan(&lang)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Error("Couldn't get user language", "UserID", userID, "Error", err.Error())
		}
		lang = defaultLanguage
	} else {
		SetCachedLanguage(userID, false, lang)
	}
	return BundleFor(lang)
}

func GetBundle(lang string) (*fluent.Bundle, bool) {
	langBundlesMutex.RLock()
	bundle, ok := LangBundles[lang]
	langBundlesMutex.RUnlock()
	return bundle, ok
}

func BundleFor(lang string) func(string, ...map[string]any) string {
	langBundlesMutex.RLock()
	bundle, ok := LangBundles[lang]
	if !ok {
		bundle, ok = LangBundles[defaultLanguage]
	}
	langBundlesMutex.RUnlock()

	if !ok {
		return func(key string, args ...map[string]any) string {
			return fmt.Sprintf("Key '%s' not found.", key)
		}
	}

	return func(key string, args ...map[string]any) string {
		variables := map[string]any{}
		if len(args) > 0 && args[0] != nil {
			variables = args[0]
		}

		message, _, err := bundle.FormatMessage(key, createFormatContext(variables))
		if err != nil {
			slog.Error("Couldn't format message", "Key", key, "Error", err.Error())
			return fmt.Sprintf("Key '%s' not found.", key)
		}

		return message
	}
}

func HumanizeTimeSince(duration time.Duration, ctx *ext.Context) string {
	var timeDuration int
	var stringKey string

	i18n := Get(ctx)
	switch {
	case duration < time.Minute:
		timeDuration = int(duration.Seconds())
		stringKey = "relative-duration-seconds"
	case duration < time.Hour:
		timeDuration = int(duration.Minutes())
		stringKey = "relative-duration-minutes"
	case duration < 24*time.Hour:
		timeDuration = int(duration.Hours())
		stringKey = "relative-duration-hours"
	default:
		timeDuration = int(duration.Hours() / 24)
		stringKey = "relative-duration-days"
	}

	return i18n(stringKey, map[string]any{"count": timeDuration})
}
