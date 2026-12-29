// Package localization provides internationalized message bundles for the bot.
package localization

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/lus/fluent.go/fluent"
	"golang.org/x/text/language"

	"github.com/ruizlenato/smudgelord/internal/database"
)

const (
	defaultLanguage     = "en_US"
	maxLangCacheEntries = 50000
)

//go:embed locales/*.ftl
var localesFS embed.FS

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

func AvailableLocales() []string {
	localesMutex.Lock()
	locales := make([]string, len(loadedLocales))
	copy(locales, loadedLocales)
	localesMutex.Unlock()
	return locales
}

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
		if _, ok := chatLangCache[chatID]; !ok && len(chatLangCache) >= maxLangCacheEntries {
			clear(chatLangCache)
		}
		chatLangCache[chatID] = lang
	} else {
		if _, ok := userLangCache[chatID]; !ok && len(userLangCache) >= maxLangCacheEntries {
			clear(userLangCache)
		}
		userLangCache[chatID] = lang
	}
	langCacheMu.Unlock()
}

func LoadLanguages() error {
	entries, err := fs.ReadDir(localesFS, "locales")
	if err != nil {
		return fmt.Errorf("failed to read locales directory: %w", err)
	}

	bundles := make(map[string]*fluent.Bundle, len(entries))
	locales := make([]string, 0, len(entries))
	var loadErrs []error

	for _, entry := range entries {
		if entry.IsDir() || path.Ext(entry.Name()) != ".ftl" {
			continue
		}

		filePath := path.Join("locales", entry.Name())
		langCode, bundle, err := loadLanguageFile(filePath)
		if err != nil {
			loadErrs = append(loadErrs, err)
			continue
		}

		bundles[langCode] = bundle
		locales = append(locales, langCode)
	}

	slices.Sort(locales)

	langBundlesMutex.Lock()
	clear(LangBundles)
	for langCode, bundle := range bundles {
		LangBundles[langCode] = bundle
	}
	langBundlesMutex.Unlock()

	localesMutex.Lock()
	loadedLocales = locales
	database.AvailableLocales = make([]string, len(loadedLocales))
	copy(database.AvailableLocales, loadedLocales)
	localesMutex.Unlock()

	return errors.Join(loadErrs...)
}

func loadLanguageFile(filePath string) (string, *fluent.Bundle, error) {
	langCode := strings.TrimSuffix(path.Base(filePath), path.Ext(filePath))
	data, err := localesFS.ReadFile(filePath)
	if err != nil {
		return "", nil, fmt.Errorf("read language file %s: %w", filePath, err)
	}

	resource, parseErrors := fluent.NewResource(string(data))
	if len(parseErrors) > 0 {
		return "", nil, fmt.Errorf("parse language file %s: %v", filePath, parseErrors)
	}

	langTag, err := language.Parse(langCode)
	if err != nil {
		return "", nil, fmt.Errorf("parse language tag %q: %w", langCode, err)
	}

	langBundle := fluent.NewBundle(langTag)
	if errs := langBundle.AddResource(resource); len(errs) > 0 {
		return "", nil, fmt.Errorf("add resource for %s: %v", langCode, errs)
	}

	return langCode, langBundle, nil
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
