// Package sudoers manages bot administrator users and permissions.
package sudoers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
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
	announceSendInterval     = 35 * time.Millisecond
)

type announceFailure struct {
	ChatID   int64  `json:"chat_id"`
	Stage    string `json:"stage"`
	Category string `json:"category"`
	Error    string `json:"error"`
}

type announceFailureReport struct {
	GeneratedAt   string            `json:"generated_at"`
	Language      string            `json:"language"`
	BroadcastType string            `json:"broadcast_type"`
	Sent          int               `json:"sent"`
	Unsent        int               `json:"unsent"`
	Unknown       int               `json:"delivery_unknown"`
	Failures      []announceFailure `json:"failures"`
}

func announceLanguageBlocks(id string) []gotgbot.InputRichBlock {
	availableLocales := localization.AvailableLocales()
	buttons := make([]gotgbot.RichMessageButton, 0, len(availableLocales))
	for _, locale := range availableLocales {
		loaded, ok := localization.GetBundle(locale)
		if !ok {
			slog.Error("Language not found in the cache", "lang", locale)
			continue
		}

		languageFlag, _, _ := loaded.FormatMessage("language-flag")
		languageName, _, _ := loaded.FormatMessage("language-name")

		buttons = append(buttons, utils.RichButton(languageFlag+languageName, "primary", fmt.Sprintf("announce:lang:%s:%s", locale, id)))
	}

	blocks := []gotgbot.InputRichBlock{utils.RichParagraph(utils.RichBold("Choose a language:"))}
	for _, button := range buttons {
		blocks = append(blocks, utils.RichButtons("center", button))
	}

	return blocks
}

func announceTypeBlocks(id string) []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		utils.RichParagraph(utils.RichBold("Choose broadcast type:")),
		utils.RichButtons("center", utils.RichButton("Users", "primary", "announce:type:users:"+id)),
		utils.RichButtons("center", utils.RichButton("Groups", "primary", "announce:type:groups:"+id)),
		utils.RichButtons("center", utils.RichButton("All", "primary", "announce:type:all:"+id)),
	}
}

func announceConfirmBlocks(id string, content announceContent) []gotgbot.InputRichBlock {
	blocks := make([]gotgbot.InputRichBlock, 0, len(content.blocks)+3)
	blocks = append(blocks, content.blocks...)
	blocks = append(blocks,
		utils.RichDivider(),
		utils.RichParagraph(utils.RichBold("Do you really want to send this message?")),
		utils.RichButtons("center",
			utils.RichButton("Yes", "success", "announce:confirm:yes:"+id),
			utils.RichButton("No", "danger", "announce:confirm:no:"+id),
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
			utils.RichBold("Unconfirmed:"),
			utils.RichText(fmt.Sprintf(" %d", errorCount)),
		),
	}
}

func announceReportBlocks(successCount, errorCount, unknownCount int) []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		utils.RichParagraph(
			utils.RichBold("Messages sent successfully:"),
			utils.RichText(fmt.Sprintf(" %d", successCount)),
		),
		utils.RichParagraph(
			utils.RichBold("Messages unsent:"),
			utils.RichText(fmt.Sprintf(" %d", errorCount)),
		),
		utils.RichParagraph(utils.RichBold("Delivery unknown:"), utils.RichText(fmt.Sprintf(" %d", unknownCount))),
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
		return time.Duration(telegramErr.ResponseParams.RetryAfter) * time.Second, true
	}

	return announceDefaultFloodWait, true
}

func waitAnnouncement(ctx context.Context, until time.Time) error {
	if delay := time.Until(until); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func sendAnnounce(ctx context.Context, b *gotgbot.Bot, chatID int64, content announceContent, onPause func(time.Time)) (string, error) {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return "canceled", err
		}
		stage, err := sendAnnounceOnce(ctx, b, chatID, content)
		wait, limited := announceFloodWait(err)
		if !limited || attempt == announceFloodRetries {
			return stage, err
		}
		resume := time.Now().Add(wait)
		onPause(resume)
		if err := waitAnnouncement(ctx, resume); err != nil {
			return stage, err
		}
	}
}

func isPermanentAnnounceError(err error) bool {
	if err == nil {
		return false
	}
	var telegramErr *gotgbot.TelegramError
	if errors.As(err, &telegramErr) && telegramErr.Code == http.StatusForbidden {
		return true
	}
	msg := strings.ToLower(err.Error())
	permanentMarkers := []string{
		"forbidden:",
		"chat not found",
		"group chat was upgraded to a supergroup chat",
		"topic_closed",
		"chat_restricted",
		"not enough rights",
		"need administrator rights",
		"channel direct messages topic must be specified",
		"chat_write_forbidden",
		"peer_id_invalid",
		"user_is_blocked",
		"have no rights to send a message",
	}
	for _, marker := range permanentMarkers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func announceErrorCategory(err error) string {
	var api *gotgbot.TelegramError
	if !errors.As(err, &api) || api.Code >= 500 || api.Code == http.StatusRequestTimeout {
		return "delivery_unknown"
	}
	if api.Code == http.StatusTooManyRequests {
		return "rate_limited"
	}
	if isPermanentAnnounceError(err) {
		return "permanent"
	}
	return "rejected"
}

func canFallbackAnnounce(err error) bool {
	var api *gotgbot.TelegramError
	if !errors.As(err, &api) || api.Code != http.StatusBadRequest || isPermanentAnnounceError(err) {
		return false
	}
	description := strings.ToLower(api.Description)
	for _, marker := range []string{"can't parse entities", "can't parse rich message", "invalid rich message", "unsupported rich message", "rich messages are not supported", "unsupported block type"} {
		if strings.Contains(description, marker) {
			return true
		}
	}
	return false
}

func sendAnnounceOnce(ctx context.Context, b *gotgbot.Bot, chatID int64, content announceContent) (string, error) {
	if len(content.blocks) > 0 {
		_, err := b.SendRichMessageWithContext(ctx, chatID, gotgbot.InputRichMessage{Blocks: content.blocks}, &gotgbot.SendRichMessageOpts{})
		if err == nil {
			return "", nil
		}
		if !canFallbackAnnounce(err) || content.text == "" || ctx.Err() != nil {
			return "rich", err
		}

		_, classicErr := b.SendMessageWithContext(ctx, chatID, content.text, &gotgbot.SendMessageOpts{Entities: content.entities})
		if classicErr == nil {
			return "", nil
		}
		return "classic", fmt.Errorf("rich: %v | classic: %w", err, classicErr)
	}

	_, err := b.SendMessageWithContext(ctx, chatID, content.text, &gotgbot.SendMessageOpts{Entities: content.entities})
	if err == nil {
		return "", nil
	}
	return "classic", err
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

	var successCount, errorCount, unknownCount int
	ctx := utils.ShutdownContext()
	var nextSend time.Time
	failures := make([]announceFailure, 0, 32)
	lastProgress := time.Now()

	for index, target := range chatIDs {
		if waitAnnouncement(ctx, nextSend) != nil {
			return
		}
		nextSend = time.Now().Add(announceSendInterval)
		onPause := func(resume time.Time) {
			blocks := announceProgressBlocks(index, successCount, len(failures), len(chatIDs))
			blocks = append(blocks, utils.RichParagraph(utils.RichText("Rate limited. Resuming at "+resume.UTC().Format(time.RFC3339))))
			editAnnounceMessage(b, chatID, messageID, blocks)
		}
		stage, err := sendAnnounce(ctx, b, target, content, onPause)
		if ctx.Err() != nil {
			return
		}
		if wait, limited := announceFloodWait(err); limited && index+1 < len(chatIDs) {
			nextSend = time.Now().Add(wait)
			onPause(nextSend)
			lastProgress = time.Now()
		}
		if err != nil {
			category := announceErrorCategory(err)
			if category == "delivery_unknown" {
				unknownCount++
			} else {
				errorCount++
			}
			failures = append(failures, announceFailure{ChatID: target, Stage: stage, Category: category, Error: err.Error()})
		} else {
			successCount++
		}

		if index+1 < len(chatIDs) && time.Since(lastProgress) >= announceProgressInterval {
			lastProgress = time.Now()
			editAnnounceMessage(b, chatID, messageID, announceProgressBlocks(index+1, successCount, len(failures), len(chatIDs)))
		}
	}

	slog.Info("Announce broadcast finished", "Lang", lang, "Type", broadcastType, "Sent", successCount, "Unsent", errorCount, "Unknown", unknownCount)
	editAnnounceMessage(b, chatID, messageID, announceReportBlocks(successCount, errorCount, unknownCount))

	if len(failures) > 0 {
		sendAnnounceFailureReport(b, failures, successCount, errorCount, unknownCount, lang, broadcastType)
	}
}

func sendAnnounceFailureReport(b *gotgbot.Bot, failures []announceFailure, successCount, errorCount, unknownCount int, lang, broadcastType string) {
	report := announceFailureReport{
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Language:      lang,
		BroadcastType: broadcastType,
		Sent:          successCount,
		Unsent:        errorCount,
		Unknown:       unknownCount,
		Failures:      failures,
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		slog.Error("Couldn't encode announce failure report", "Error", err.Error())
		return
	}

	filename := fmt.Sprintf("announce-errors-%s.json", time.Now().UTC().Format("20060102-150405"))
	caption := fmt.Sprintf("<b>Announce:</b> %d sent, %d unsent, %d unknown", successCount, errorCount, unknownCount)

	if _, err := b.SendDocument(config.OwnerID, gotgbot.InputFileByReader(filename, bytes.NewReader(data)), &gotgbot.SendDocumentOpts{
		Caption:   caption,
		ParseMode: gotgbot.ParseModeHTML,
	}); err != nil {
		slog.Error("Couldn't send announce failure report", "Error", err.Error())
	}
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

		id := beginAnnouncement(message.Chat.Id, content)

		_, _ = b.SendRichMessage(message.Chat.Id, gotgbot.InputRichMessage{Blocks: announceLanguageBlocks(id)}, &gotgbot.SendRichMessageOpts{
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: message.MessageId},
		})

		return nil
	}

	parts := strings.Split(callbackData, ":")
	if len(parts) != 4 || parts[0] != "announce" || ctx.CallbackQuery.From.Id != config.OwnerID {
		return nil
	}
	action, value, id := parts[1], parts[2], parts[3]
	if action == "lang" {
		if _, ok := localization.GetBundle(value); !ok {
			return nil
		}
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	msgID := ctx.CallbackQuery.Message.GetMessageId()
	campaign, ok := advanceAnnouncement(chat.Id, id, action, value)
	if !ok {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: "This action has expired."})
		return nil
	}
	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
	switch action {
	case "lang":
		updateAnnounceMessage(b, chat.Id, msgID, announceTypeBlocks(id))
	case "type":
		updateAnnounceMessage(b, chat.Id, msgID, announceConfirmBlocks(id, campaign.content))
	case "confirm":
		if value == "no" {
			updateAnnounceMessage(b, chat.Id, msgID, []gotgbot.InputRichBlock{
				utils.RichParagraph(utils.RichBold("Broadcast canceled.")),
			})
			return nil
		}
		editAnnounceMessage(b, chat.Id, msgID, announceSendingBlocks())
		go announceBroadcast(b, chat.Id, msgID, campaign.content, campaign.lang, campaign.broadcastType)
	}
	return nil
}

func Load(dispatcher *ext.Dispatcher) {
	dispatcher.AddHandler(handlers.NewCommand("announce", announceHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("announce"), announceHandler))
}
