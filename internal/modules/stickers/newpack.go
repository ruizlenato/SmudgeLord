package stickers

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/telegram/conversation"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

func newPackHandler(manager *conversation.Manager, b *gotgbot.Bot, ctx *ext.Context) error {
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

	conv := manager.Start(ctx.EffectiveMessage.Chat.Id, ctx.EffectiveUser.Id, &conversation.ConversationOptions{
		Timeout:       3 * time.Minute,
		AbortKeywords: []string{"cancel", "abort", "stop"},
	})
	defer conv.End()

	conversationCtx := conv.Context()
	titleMsg, err := conv.Ask(conversationCtx, i18n("stickers-newpack-title-request"), &gotgbot.SendMessageOpts{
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
	emojiPrompt, err := conv.SendMessage(conversationCtx, i18n("stickers-newpack-emoji-request"), &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{
			{Text: i18n("stickers-newpack-skip-button"), CallbackData: skipToken},
		}}},
	})
	if err != nil {
		if promptID := conv.GetLastMessageID(); promptID != titlePromptID {
			return handleConversationError(b, ctx, err, i18n, promptID, false)
		}
		return handleConversationError(b, ctx, err, i18n, titlePromptID, true)
	}
	if emojiPrompt == nil {
		return handleConversationError(b, ctx, errors.New("no emoji prompt"), i18n, titlePromptID, true)
	}

	response, err := conv.AwaitMessageOrCallback(conversationCtx, emojiPrompt.MessageId, skipToken)
	if err != nil {
		return handleConversationError(b, ctx, err, i18n, emojiPrompt.MessageId, false)
	}
	conversationCanceled := func() error {
		return handleConversationError(b, ctx, conversation.ErrConversationCanceled, i18n, emojiPrompt.MessageId, false)
	}
	if conversationCtx.Err() != nil {
		return conversationCanceled()
	}

	packEmoji := defaultStickerEmoji
	if response.Callback != nil {
		_, _ = b.AnswerCallbackQuery(response.Callback.Id, nil)
	} else if msg := response.Message; msg != nil {
		packEmoji = strings.TrimSpace(msg.GetText())
		if packEmoji == "" {
			packEmoji = strings.TrimSpace(msg.Caption)
		}
		_, _ = b.DeleteMessage(chatID, msg.MessageId, nil)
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
	if conversationCtx.Err() != nil {
		return conversationCanceled()
	}
	packName, err := generateUniqueStickerSetName(b, ctx.EffectiveUser.Id)
	if conversationCtx.Err() != nil {
		return conversationCanceled()
	}
	if err != nil {
		if errors.Is(err, errNoStickerSetName) {
			_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("sticker-max-packs-reached", map[string]any{"maxPacks": maxPacks}), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
			return nil
		}
		sendKangErrorMessage(b, ctx.EffectiveMessage.Chat.Id, ctx.EffectiveMessage.MessageId, ctx.EffectiveUser.Id, i18n, "Couldn't generate sticker set name", err)
		return nil
	}

	uploadedFileID, err := prepareStickerUploadContext(conversationCtx, b, ctx.EffectiveUser.Id, fileID, stickerType, stickerAction)
	if conversationCtx.Err() != nil {
		return conversationCanceled()
	}
	if err != nil {
		if isPrivateStartRequiredError(err) {
			_, _ = b.DeleteMessage(chatID, emojiPrompt.MessageId, nil)
			sendPrivateStartRequiredMessage(b, telegram.EphemeralTargetForMessage(ctx.EffectiveMessage), ctx.EffectiveMessage.MessageId, i18n)
			return nil
		}
		sendKangErrorMessage(b, ctx.EffectiveMessage.Chat.Id, ctx.EffectiveMessage.MessageId, ctx.EffectiveUser.Id, i18n, "Couldn't upload sticker file", err)
		return nil
	}

	_, err = b.CreateNewStickerSetWithContext(conversationCtx, ctx.EffectiveUser.Id, packName, packTitle, []gotgbot.InputSticker{{
		Sticker:   gotgbot.InputFileByID(uploadedFileID),
		Format:    stickerType,
		EmojiList: []string{packEmoji},
	}}, nil)
	if err != nil {
		if conversationCtx.Err() != nil {
			return conversationCanceled()
		}
		if isPrivateStartRequiredError(err) {
			_, _ = b.DeleteMessage(chatID, emojiPrompt.MessageId, nil)
			sendPrivateStartRequiredMessage(b, telegram.EphemeralTargetForMessage(ctx.EffectiveMessage), ctx.EffectiveMessage.MessageId, i18n)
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
