package stickers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers/filters/callbackquery"

	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/telegram/conversation"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

func newPackHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}
	if sendAnonymousAdminNotice(b, ctx) {
		return nil
	}
	i18n := localization.Get(ctx)
	if ctx.EffectiveMessage.ReplyToMessage == nil {
		_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("kang-no-reply-provided"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		})
		return nil
	}

	stickerAction, stickerType, fileID := getFileIDAndType(ctx.EffectiveMessage.ReplyToMessage)
	if stickerType == "" {
		_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("sticker-invalid-media-type"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		})
		return nil
	}

	if _, err := syncUserPacks(b, ctx.EffectiveUser.Id); err != nil {
		sendKangErrorMessage(b, ctx.EffectiveMessage.Chat.Id, ctx.EffectiveMessage.MessageId, ctx.EffectiveUser.Id, i18n, "Couldn't sync sticker packs", err)
		return nil
	}

	count, err := getUserPacksCount(ctx.EffectiveUser.Id)
	if err != nil {
		sendKangErrorMessage(b, ctx.EffectiveMessage.Chat.Id, ctx.EffectiveMessage.MessageId, ctx.EffectiveUser.Id, i18n, "Couldn't get user packs count", err)
		return nil
	}
	if count >= maxPacks {
		_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("sticker-max-packs-reached", map[string]any{"maxPacks": maxPacks}), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}

	manager := ensureConversationManager(b)
	if manager == nil {
		sendMigrationNotice(b, ctx.EffectiveMessage.Chat.Id, int(ctx.EffectiveMessage.MessageId), i18n)
		return nil
	}
	conv := manager.Start(ctx.EffectiveMessage.Chat.Id, ctx.EffectiveUser.Id, &conversation.ConversationOptions{
		Timeout:       3 * time.Minute,
		AbortKeywords: []string{"cancel", "abort", "stop"},
	})
	if conv == nil {
		sendMigrationNotice(b, ctx.EffectiveMessage.Chat.Id, int(ctx.EffectiveMessage.MessageId), i18n)
		return nil
	}
	defer conv.End()

	titleMsg, err := conv.Ask(context.Background(), i18n("stickers-newpack-title-request"), &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		ReplyMarkup:     gotgbot.ForceReply{ForceReply: true, Selective: true},
	})
	titlePromptID := conv.GetLastMessageID()
	if err != nil {
		return handleConversationError(b, ctx, err, i18n, titlePromptID, true)
	}
	if titleMsg == nil {
		return handleConversationError(b, ctx, errors.New("no title response"), i18n, titlePromptID, true)
	}

	chatID := ctx.EffectiveMessage.Chat.Id
	if ok, _ := b.DeleteMessage(chatID, titleMsg.MessageId, nil); ok && titlePromptID > 0 {
		_, _ = b.DeleteMessage(chatID, titlePromptID, nil)
	}

	skipToken := fmt.Sprintf("newpackSkip:%d:%d", ctx.EffectiveUser.Id, time.Now().UnixNano())
	emojiPrompt, err := b.SendMessage(chatID, i18n("stickers-newpack-emoji-request"), &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{
			{Text: i18n("stickers-newpack-skip-button"), CallbackData: skipToken},
		}}},
	})
	if err != nil {
		return handleConversationError(b, ctx, err, i18n, titlePromptID, true)
	}

	packEmoji, emojiReplyID, err := awaitEmojiOrSkip(b, ctx, emojiPrompt.MessageId, skipToken)
	if err != nil {
		return handleConversationError(b, ctx, err, i18n, emojiPrompt.MessageId, false)
	}

	if emojiReplyID > 0 {
		_, _ = b.DeleteMessage(chatID, emojiReplyID, nil)
	}
	// Edit the emoji prompt to show "creating pack" status
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
		Text:      i18n("sticker-creating-pack"),
		ChatId:    chatID,
		MessageId: emojiPrompt.MessageId,
		ParseMode: gotgbot.ParseModeHTML,
	})

	packTitle := strings.TrimSpace(titleMsg.GetText())
	if packTitle == "" {
		packTitle = i18n("stickers-newpack-default-title")
	}
	if packEmoji == "" || strings.EqualFold(packEmoji, "skip") || strings.EqualFold(packEmoji, "pular") || strings.EqualFold(packEmoji, i18n("stickers-newpack-skip-button")) {
		packEmoji = defaultStickerEmoji
	}
	packName, err := generateUniqueStickerSetName(b, ctx.EffectiveUser.Id)
	if err != nil {
		if errors.Is(err, errNoStickerSetName) {
			_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("sticker-max-packs-reached", map[string]any{"maxPacks": maxPacks}), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
			return nil
		}
		sendKangErrorMessage(b, ctx.EffectiveMessage.Chat.Id, ctx.EffectiveMessage.MessageId, ctx.EffectiveUser.Id, i18n, "Couldn't generate sticker set name", err)
		return nil
	}

	uploadedFileID, err := prepareStickerUpload(b, ctx.EffectiveUser.Id, fileID, stickerType, stickerAction)
	if err != nil {
		if isPrivateStartRequiredError(err) {
			_, _ = b.DeleteMessage(chatID, emojiPrompt.MessageId, nil)
			sendPrivateStartRequiredMessage(b, ctx.EffectiveMessage.Chat.Id, ctx.EffectiveUser.Id, ctx.EffectiveMessage.MessageId, i18n)
			return nil
		}
		sendKangErrorMessage(b, ctx.EffectiveMessage.Chat.Id, ctx.EffectiveMessage.MessageId, ctx.EffectiveUser.Id, i18n, "Couldn't upload sticker file", err)
		return nil
	}

	_, err = b.CreateNewStickerSet(ctx.EffectiveUser.Id, packName, packTitle, []gotgbot.InputSticker{{
		Sticker:   gotgbot.InputFileByID(uploadedFileID),
		Format:    stickerType,
		EmojiList: []string{packEmoji},
	}}, nil)
	if err != nil {
		if isPrivateStartRequiredError(err) {
			_, _ = b.DeleteMessage(chatID, emojiPrompt.MessageId, nil)
			sendPrivateStartRequiredMessage(b, ctx.EffectiveMessage.Chat.Id, ctx.EffectiveUser.Id, ctx.EffectiveMessage.MessageId, i18n)
			return nil
		}
		sendKangErrorMessage(b, ctx.EffectiveMessage.Chat.Id, ctx.EffectiveMessage.MessageId, ctx.EffectiveUser.Id, i18n, "Couldn't create sticker set", err)
		return nil
	}

	if err := createPack(ctx.EffectiveUser.Id, packName); err != nil {
		slog.Error("Couldn't save pack to database", "error", err)
	}

	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
		Text: i18n("stickers-newpack-success", map[string]any{
			"packTitle": utils.SanitizeTelegramHTML(packTitle),
			"packEmoji": utils.EscapeHTML(packEmoji),
		}),
		ChatId:    chatID,
		MessageId: emojiPrompt.MessageId,
		ParseMode: gotgbot.ParseModeHTML,
		ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{
			{{Text: i18n("sticker-newpack-button"), Url: "https://t.me/addstickers/" + packName}},
		}},
	})
	return nil
}

type emojiResult struct {
	text  string
	msgID int64
}

func awaitEmojiOrSkip(b *gotgbot.Bot, ctx *ext.Context, replyToMessageID int64, skipToken string) (string, int64, error) {
	if convDispatcher == nil || ctx.EffectiveUser == nil || ctx.EffectiveChat == nil {
		return "", 0, errors.New("conversation unavailable")
	}

	chatID := ctx.EffectiveChat.Id
	userID := ctx.EffectiveUser.Id
	msgCh := make(chan emojiResult, 1)
	skipCh := make(chan struct{}, 1)

	msgHandler := handlers.NewMessage(func(m *gotgbot.Message) bool {
		return m != nil && m.Chat.Id == chatID && m.From != nil && m.From.Id == userID && m.ReplyToMessage != nil && m.ReplyToMessage.MessageId == replyToMessageID
	}, func(_ *gotgbot.Bot, ectx *ext.Context) error {
		if ectx.EffectiveMessage == nil {
			return nil
		}
		text := strings.TrimSpace(ectx.EffectiveMessage.GetText())
		if text == "" {
			text = strings.TrimSpace(ectx.EffectiveMessage.Caption)
		}
		select {
		case msgCh <- emojiResult{text: text, msgID: ectx.EffectiveMessage.MessageId}:
		default:
		}
		return nil
	})

	skipHandler := handlers.NewCallback(callbackquery.Equal(skipToken), func(bot *gotgbot.Bot, ectx *ext.Context) error {
		if ectx.CallbackQuery == nil || ectx.CallbackQuery.From.Id != userID {
			return nil
		}
		_, _ = bot.AnswerCallbackQuery(ectx.CallbackQuery.Id, nil)
		select {
		case skipCh <- struct{}{}:
		default:
		}
		return nil
	})

	const group = -99
	convDispatcher.AddHandlerToGroup(msgHandler, group)
	convDispatcher.AddHandlerToGroup(skipHandler, group)
	defer convDispatcher.RemoveHandlerFromGroup(msgHandler.Name(), group)
	defer convDispatcher.RemoveHandlerFromGroup(skipHandler.Name(), group)

	timer := time.NewTimer(3 * time.Minute)
	defer timer.Stop()

	select {
	case result := <-msgCh:
		if strings.EqualFold(result.text, "cancel") || strings.EqualFold(result.text, "abort") || strings.EqualFold(result.text, "stop") {
			return "", 0, conversation.ErrConversationAborted
		}
		return result.text, result.msgID, nil
	case <-skipCh:
		return defaultStickerEmoji, 0, nil
	case <-timer.C:
		return "", 0, conversation.ErrConversationTimeout
	}
}

func generateStickerSetTitle(firstName, username string, packNum int) string {
	nameTitle := firstName
	if username != "" {
		nameTitle = "@" + username
	}
	if len([]rune(nameTitle)) > 35 {
		nameTitle = string([]rune(nameTitle)[:35])
	}
	if packNum > 0 {
		return fmt.Sprintf("%s's SmudgeLord Pack %d", nameTitle, packNum+1)
	}
	return fmt.Sprintf("%s's SmudgeLord Pack", nameTitle)
}
