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
	target := telegram.EphemeralTargetForMessage(ctx.EffectiveMessage)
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
		sendKangErrorMessage(b, target, ctx.EffectiveMessage.MessageId, i18n, "Couldn't sync sticker packs", err)
		return nil
	}

	count, err := getUserPacksCount(ctx.EffectiveUser.Id)
	if err != nil {
		sendKangErrorMessage(b, target, ctx.EffectiveMessage.MessageId, i18n, "Couldn't get user packs count", err)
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
	emojiPrompt, response, err := conv.AskMessageOrCallback(conversationCtx, i18n("stickers-newpack-emoji-request"), &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{
			{Text: i18n("stickers-newpack-skip-button"), CallbackData: skipToken},
		}}},
	}, skipToken)
	if err != nil {
		if promptID := conv.GetLastMessageID(); promptID != titlePromptID {
			return handleConversationError(b, ctx, err, i18n, promptID, false)
		}
		return handleConversationError(b, ctx, err, i18n, titlePromptID, true)
	}
	conversationCanceled := func() error {
		return handleConversationError(b, ctx, conversation.ErrConversationCanceled, i18n, emojiPrompt.MessageId, false)
	}
	if conversationCtx.Err() != nil {
		return conversationCanceled()
	}

	packEmoji := defaultStickerEmoji
	if msg := response.Message; msg != nil {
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
	uploadedFileID, err := prepareStickerUploadContext(conversationCtx, b, ctx.EffectiveUser.Id, fileID, stickerType, stickerAction)
	if conversationCtx.Err() != nil {
		return conversationCanceled()
	}
	if err != nil {
		if isPrivateStartRequiredError(err) {
			_, _ = b.DeleteMessage(chatID, emojiPrompt.MessageId, nil)
			sendPrivateStartRequiredMessage(b, target, ctx.EffectiveMessage.MessageId, i18n)
			return nil
		}
		sendKangErrorMessage(b, target, ctx.EffectiveMessage.MessageId, i18n, "Couldn't upload sticker file", err)
		return nil
	}

	packName, err := createConversationPack(conversationCtx, b, ctx.EffectiveUser.Id, packTitle, []gotgbot.InputSticker{{
		Sticker:   gotgbot.InputFileByID(uploadedFileID),
		Format:    stickerType,
		EmojiList: []string{packEmoji},
	}})
	if err != nil {
		if errors.Is(err, errPackCreationUnconfirmed) {
			slog.Warn("Couldn't confirm sticker pack creation", "name", packName, "error", err)
			sendUnconfirmedPackNotice(b, target, ctx.EffectiveMessage.MessageId, emojiPrompt.MessageId)
			return nil
		}
		if conversationCtx.Err() != nil {
			return conversationCanceled()
		}
		if errors.Is(err, errNoStickerSetName) {
			_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("sticker-max-packs-reached", map[string]any{"maxPacks": maxPacks}), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
			return nil
		}
		if isPrivateStartRequiredError(err) {
			_, _ = b.DeleteMessage(chatID, emojiPrompt.MessageId, nil)
			sendPrivateStartRequiredMessage(b, target, ctx.EffectiveMessage.MessageId, i18n)
			return nil
		}
		sendKangErrorMessage(b, target, ctx.EffectiveMessage.MessageId, i18n, "Couldn't create sticker set", err)
		return nil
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

func sendUnconfirmedPackNotice(b *gotgbot.Bot, target telegram.EphemeralTarget, commandID, promptID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), packLookupTimeout)
	defer cancel()
	_, _ = b.DeleteMessageWithContext(ctx, target.Chat.Id, promptID, nil)
	_ = telegram.SendEphemeralText(ctx, b, target, telegram.PrivateOnly,
		"I couldn't confirm whether the pack was created. Check /mypacks in private before trying again.",
		&gotgbot.SendMessageOpts{ReplyParameters: &gotgbot.ReplyParameters{MessageId: commandID}})
}

func createConversationPack(ctx context.Context, b *gotgbot.Bot, userID int64, title string, stickers []gotgbot.InputSticker) (string, error) {
	unlock := lockPackCreation(userID)
	defer unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}

	nameCtx, cancelNameLookup := context.WithTimeout(ctx, packLookupTimeout)
	name, err := generateUniqueStickerSetNameContext(nameCtx, b, userID)
	cancelNameLookup()
	if err != nil {
		return "", err
	}
	completionCtx := context.WithoutCancel(ctx)
	createCtx, cancelCreate := context.WithTimeout(completionCtx, packCreateTimeout)
	if err := ctx.Err(); err != nil {
		cancelCreate()
		return "", err
	}
	created, createErr := b.CreateNewStickerSetWithContext(createCtx, userID, name, title, stickers, &gotgbot.CreateNewStickerSetOpts{
		RequestOpts: &gotgbot.RequestOpts{Timeout: packCreateTimeout},
	})
	cancelCreate()
	if !created || createErr != nil {
		if isPackCreationRejected(createErr) {
			return name, createErr
		}

		lookupCtx, cancelLookup := context.WithTimeout(completionCtx, packLookupTimeout)
		lookup := lookupStickerSetContext(lookupCtx, b, name)
		cancelLookup()
		if lookup.err != nil || lookup.set == nil || lookup.set.Name != name || lookup.set.Title != title {
			invalidatePackSync(userID)
			return name, errors.Join(errPackCreationUnconfirmed, createErr, lookup.err)
		}
	}

	storeCtx, cancelStore := context.WithTimeout(completionCtx, packLookupTimeout)
	defer cancelStore()
	if err := createPackContext(storeCtx, userID, name); err != nil {
		invalidatePackSync(userID)
		slog.Error("Couldn't save confirmed sticker pack to database", "name", name, "error", err)
	}
	return name, nil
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
