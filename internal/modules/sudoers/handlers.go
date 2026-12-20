// Package sudoers manages bot administrator users and permissions.
package sudoers

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers/filters/callbackquery"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/database"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	announceProgressInterval = 5 * time.Second
	announceFloodRetries     = 5
	announceDefaultFloodWait = 5 * time.Second
	announceMaxFloodWait     = 60 * time.Second
)

var announceState struct {
	mu            sync.Mutex
	content       announceContent
	lang          string
	broadcastType string
}

func announceSetContent(content announceContent) {
	announceState.mu.Lock()
	defer announceState.mu.Unlock()
	announceState.content = content
	announceState.lang = ""
	announceState.broadcastType = ""
}

func announceSetLang(lang string) {
	announceState.mu.Lock()
	defer announceState.mu.Unlock()
	announceState.lang = lang
	announceState.broadcastType = ""
}

func announceSetType(broadcastType string) {
	announceState.mu.Lock()
	defer announceState.mu.Unlock()
	announceState.broadcastType = broadcastType
}

func announceReset() {
	announceState.mu.Lock()
	defer announceState.mu.Unlock()
	announceState.content = announceContent{}
	announceState.lang = ""
	announceState.broadcastType = ""
}

func announceSnapshot() (announceContent, string, string) {
	announceState.mu.Lock()
	defer announceState.mu.Unlock()
	return announceState.content, announceState.lang, announceState.broadcastType
}

func announceLanguageBlocks() []gotgbot.InputRichBlock {
	buttons := make([]gotgbot.RichMessageButton, 0, len(database.AvailableLocales))
	for _, locale := range database.AvailableLocales {
		loaded, ok := localization.LangBundles[locale]
		if !ok {
			slog.Error("Language not found in the cache", "lang", locale)
			os.Exit(1)
		}

		languageFlag, _, _ := loaded.FormatMessage("language-flag")
		languageName, _, _ := loaded.FormatMessage("language-name")

		buttons = append(buttons, utils.RichButton(languageFlag+languageName, "primary", fmt.Sprintf("announce:lang:%s", locale)))
	}

	blocks := []gotgbot.InputRichBlock{utils.RichParagraph(utils.RichBold("Choose a language:"))}
	for _, button := range buttons {
		blocks = append(blocks, utils.RichButtons("center", button))
	}

	return blocks
}

func announceTypeBlocks() []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		utils.RichParagraph(utils.RichBold("Choose broadcast type:")),
		utils.RichButtons("center", utils.RichButton("Users", "primary", "announce:type:users")),
		utils.RichButtons("center", utils.RichButton("Groups", "primary", "announce:type:groups")),
		utils.RichButtons("center", utils.RichButton("All", "primary", "announce:type:all")),
	}
}

func announceConfirmBlocks(content announceContent) []gotgbot.InputRichBlock {
	blocks := make([]gotgbot.InputRichBlock, 0, len(content.blocks)+3)
	blocks = append(blocks, content.blocks...)
	blocks = append(blocks,
		utils.RichDivider(),
		utils.RichParagraph(utils.RichBold("Do you really want to send this message?")),
		utils.RichButtons("center",
			utils.RichButton("Yes", "success", "announce:confirm:yes"),
			utils.RichButton("No", "danger", "announce:confirm:no"),
		),
	)

	return blocks
}

func announceSendingBlocks() []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		utils.RichParagraph(utils.RichBold("Sending…")),
	}
}

func announceProgressBlocks(processed, successCount, errorCount, total int) []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		utils.RichParagraph(utils.RichBold("Sending…")),
		utils.RichParagraph(utils.RichText(fmt.Sprintf("%d/%d", processed, total))),
		utils.RichParagraph(
			utils.RichBold("Sent:"),
			utils.RichText(fmt.Sprintf(" %d", successCount)),
			utils.RichText("  "),
			utils.RichBold("Unsent:"),
			utils.RichText(fmt.Sprintf(" %d", errorCount)),
		),
	}
}

func announceReportBlocks(successCount, errorCount int) []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		utils.RichParagraph(
			utils.RichBold("Messages sent successfully:"),
			utils.RichText(fmt.Sprintf(" %d", successCount)),
		),
		utils.RichParagraph(
			utils.RichBold("Messages unsent:"),
			utils.RichText(fmt.Sprintf(" %d", errorCount)),
		),
	}
}

func editAnnounceMessage(b *gotgbot.Bot, chatID, messageID int64, blocks []gotgbot.InputRichBlock) {
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
		ChatId:      chatID,
		MessageId:   messageID,
		RichMessage: &gotgbot.InputRichMessage{Blocks: blocks},
	})
}

func updateAnnounceMessage(b *gotgbot.Bot, chatID, messageID int64, blocks []gotgbot.InputRichBlock) {
	if _, _, err := b.EditMessageText(&gotgbot.EditMessageTextOpts{
		ChatId:      chatID,
		MessageId:   messageID,
		RichMessage: &gotgbot.InputRichMessage{Blocks: blocks},
	}); err == nil {
		return
	}

	_, _ = b.SendRichMessage(chatID, gotgbot.InputRichMessage{Blocks: blocks}, &gotgbot.SendRichMessageOpts{})
}

func announceFloodWait(err error) (time.Duration, bool) {
	var telegramErr *gotgbot.TelegramError
	if !errors.As(err, &telegramErr) || telegramErr.Code != http.StatusTooManyRequests {
		return 0, false
	}

	if telegramErr.ResponseParams != nil && telegramErr.ResponseParams.RetryAfter > 0 {
		return min(time.Duration(telegramErr.ResponseParams.RetryAfter)*time.Second, announceMaxFloodWait), true
	}

	return announceDefaultFloodWait, true
}

func sendAnnounce(b *gotgbot.Bot, chatID int64, content announceContent) error {
	var lastErr error
	for attempt := 0; attempt < announceFloodRetries; attempt++ {
		err := sendAnnounceOnce(b, chatID, content)
		if err == nil {
			return nil
		}

		lastErr = err
		wait, isFloodWait := announceFloodWait(err)
		if !isFloodWait {
			return err
		}

		time.Sleep(wait)
	}

	return lastErr
}

func sendAnnounceOnce(b *gotgbot.Bot, chatID int64, content announceContent) error {
	if len(content.blocks) > 0 {
		_, err := b.SendRichMessage(chatID, gotgbot.InputRichMessage{Blocks: content.blocks}, &gotgbot.SendRichMessageOpts{})
		if err == nil {
			return nil
		}
		if _, isFloodWait := announceFloodWait(err); isFloodWait {
			return err
		}
	}

	_, err := b.SendMessage(chatID, content.text, &gotgbot.SendMessageOpts{Entities: content.entities})
	return err
}

func announceRecipients(lang, broadcastType string) ([]int64, error) {
	var query string
	var args []any
	switch broadcastType {
	case "groups":
		query = "SELECT id FROM chats WHERE language = ?;"
		args = []any{lang}
	case "users":
		query = "SELECT id FROM users WHERE language = ?;"
		args = []any{lang}
	default:
		query = "SELECT id FROM users WHERE language = ? UNION ALL SELECT id FROM chats WHERE language = ?;"
		args = []any{lang, lang}
	}

	rows, err := database.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	chatIDs := make([]int64, 0, 64)
	for rows.Next() {
		var chatID int64
		if err := rows.Scan(&chatID); err != nil {
			continue
		}
		chatIDs = append(chatIDs, chatID)
	}

	return chatIDs, rows.Err()
}

func announceBroadcast(b *gotgbot.Bot, chatID, messageID int64, content announceContent, lang, broadcastType string) {
	chatIDs, err := announceRecipients(lang, broadcastType)
	if err != nil {
		slog.Error("Couldn't list announce recipients", "Lang", lang, "Type", broadcastType, "Error", err.Error())
		editAnnounceMessage(b, chatID, messageID, []gotgbot.InputRichBlock{
			utils.RichParagraph(utils.RichBold("Broadcast failed:")),
			utils.RichParagraph(utils.RichText(err.Error())),
		})
		return
	}

	var successCount, errorCount int
	lastProgress := time.Now()

	for index, target := range chatIDs {
		if err := sendAnnounce(b, target, content); err != nil {
			errorCount++
		} else {
			successCount++
		}

		if index+1 < len(chatIDs) && time.Since(lastProgress) >= announceProgressInterval {
			lastProgress = time.Now()
			editAnnounceMessage(b, chatID, messageID, announceProgressBlocks(index+1, successCount, errorCount, len(chatIDs)))
		}
	}

	slog.Info("Announce broadcast finished", "Lang", lang, "Type", broadcastType, "Sent", successCount, "Unsent", errorCount)
	editAnnounceMessage(b, chatID, messageID, announceReportBlocks(successCount, errorCount))
}

func announceHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	message := ctx.EffectiveMessage
	callbackData := ""

	if ctx.CallbackQuery != nil {
		callbackData = ctx.CallbackQuery.Data
	}

	if (ctx.EffectiveUser == nil || ctx.EffectiveUser.Id != config.OwnerID) &&
		(ctx.CallbackQuery == nil || ctx.CallbackQuery.From.Id != config.OwnerID) {
		return nil
	}

	if callbackData != "" && (ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil) {
		return nil
	}

	if callbackData == "" {
		if message == nil {
			return nil
		}

		content, ok := newAnnounceContent(message)
		if !ok {
			_, _ = b.SendMessage(message.Chat.Id, "Use the command as: <code>/announce your message</code>", &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
			return nil
		}

		announceSetContent(content)

		_, _ = b.SendRichMessage(message.Chat.Id, gotgbot.InputRichMessage{Blocks: announceLanguageBlocks()}, &gotgbot.SendRichMessageOpts{
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: message.MessageId},
		})

		return nil
	}

	if strings.HasPrefix(callbackData, "announce:lang:") {
		announceSetLang(strings.TrimPrefix(callbackData, "announce:lang:"))

		chat := ctx.CallbackQuery.Message.GetChat()
		msgID := ctx.CallbackQuery.Message.GetMessageId()
		updateAnnounceMessage(b, chat.Id, msgID, announceTypeBlocks())
		return nil
	}

	if strings.HasPrefix(callbackData, "announce:type:") {
		announceSetType(strings.TrimPrefix(callbackData, "announce:type:"))

		content, _, _ := announceSnapshot()
		chat := ctx.CallbackQuery.Message.GetChat()
		msgID := ctx.CallbackQuery.Message.GetMessageId()
		updateAnnounceMessage(b, chat.Id, msgID, announceConfirmBlocks(content))
		return nil
	}

	if callbackData == "announce:confirm:no" {
		announceReset()

		if ctx.CallbackQuery != nil && ctx.CallbackQuery.Message != nil {
			chat := ctx.CallbackQuery.Message.GetChat()
			msgID := ctx.CallbackQuery.Message.GetMessageId()
			updateAnnounceMessage(b, chat.Id, msgID, []gotgbot.InputRichBlock{
				utils.RichParagraph(utils.RichBold("Broadcast canceled.")),
			})
		}
		return nil
	}

	content, lang, broadcastType := announceSnapshot()
	if callbackData != "announce:confirm:yes" || content.text == "" || lang == "" || broadcastType == "" {
		return nil
	}

	announceReset()

	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}

	chat := ctx.CallbackQuery.Message.GetChat()
	msgID := ctx.CallbackQuery.Message.GetMessageId()

	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: "Sending…"})
	editAnnounceMessage(b, chat.Id, msgID, announceSendingBlocks())

	go announceBroadcast(b, chat.Id, msgID, content, lang, broadcastType)

	return nil
}

func Load(dispatcher *ext.Dispatcher) {
	dispatcher.AddHandler(handlers.NewCommand("announce", announceHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("announce"), announceHandler))
}
