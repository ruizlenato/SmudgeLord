package stickers

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

func myPacksHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}
	if sendAnonymousAdminNotice(b, ctx) {
		return nil
	}
	i18n := localization.Get(ctx)
	if !requirePrivateChat(b, ctx, i18n) {
		return nil
	}
	knownSets, _ := syncUserPacks(b, ctx.EffectiveUser.Id)
	valid := validateUserPacksWithSets(b, ctx.EffectiveUser.Id, knownSets)
	if len(valid) == 0 {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("sticker-no-packs"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
		return nil
	}
	nameTitle := utils.EscapeHTML(getDisplayName(ctx.EffectiveUser.FirstName, ctx.EffectiveUser.Username))
	var text strings.Builder
	text.WriteString(i18n("sticker-mypacks-header", map[string]any{"userName": nameTitle}))
	text.WriteString("\n")
	for i, pack := range valid {
		mark := ""
		if pack.IsDefault {
			mark = " ✓"
		}
		fmt.Fprintf(&text, "\n%d - <a href='t.me/addstickers/%s'>%s</a>%s", i+1, pack.PackName, utils.EscapeHTML(pack.Title), mark)
	}
	_, _ = b.SendMessage(ctx.EffectiveChat.Id, text.String(), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, LinkPreviewOptions: &gotgbot.LinkPreviewOptions{IsDisabled: true}, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
	return nil
}

func switchHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}
	if sendAnonymousAdminNotice(b, ctx) {
		return nil
	}
	i18n := localization.Get(ctx)
	if !requirePrivateChat(b, ctx, i18n) {
		return nil
	}
	valid := validateUserPacks(b, ctx.EffectiveUser.Id)
	if len(valid) == 0 {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("sticker-no-packs"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}
	nameTitle := utils.EscapeHTML(getDisplayName(ctx.EffectiveUser.FirstName, ctx.EffectiveUser.Username))
	list, buttons := buildSwitchPackList(valid, ctx.EffectiveUser.Id, i18n)
	_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("sticker-switch-header", map[string]any{"userName": nameTitle})+"\n"+list, &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, LinkPreviewOptions: &gotgbot.LinkPreviewOptions{IsDisabled: true}, ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: buttons}, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
	return nil
}

func switchPackCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	parts := strings.Split(ctx.CallbackQuery.Data, " ")
	if len(parts) != 3 {
		return nil
	}
	ownerID, _ := strconv.ParseInt(parts[1], 10, 64)
	packID, _ := strconv.ParseInt(parts[2], 10, 64)
	if !telegram.IsCallbackOwner(ctx.CallbackQuery, ownerID) {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("denied-button-alert"), ShowAlert: true})
		return nil
	}
	if err := setDefaultPack(ownerID, packID); err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, ctx.CallbackQuery.From.Id, i18n, "Couldn't set default pack", err)
		return nil
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	msgID := ctx.CallbackQuery.Message.GetMessageId()
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{Text: i18n("sticker-default-changed"), ChatId: chat.Id, MessageId: msgID, ParseMode: gotgbot.ParseModeHTML})
	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
	return nil
}

func switchNoneCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	parts := strings.Split(ctx.CallbackQuery.Data, " ")
	if len(parts) != 2 {
		return nil
	}
	ownerID, _ := strconv.ParseInt(parts[1], 10, 64)
	if !telegram.IsCallbackOwner(ctx.CallbackQuery, ownerID) {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("denied-button-alert"), ShowAlert: true})
		return nil
	}
	if err := clearDefaultPack(ownerID); err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, ctx.CallbackQuery.From.Id, i18n, "Couldn't clear default pack", err)
		return nil
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	msgID := ctx.CallbackQuery.Message.GetMessageId()
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{Text: i18n("sticker-default-changed"), ChatId: chat.Id, MessageId: msgID, ParseMode: gotgbot.ParseModeHTML})
	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
	return nil
}

func delPackHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}
	if sendAnonymousAdminNotice(b, ctx) {
		return nil
	}
	i18n := localization.Get(ctx)
	if !requirePrivateChat(b, ctx, i18n) {
		return nil
	}
	valid := validateUserPacks(b, ctx.EffectiveUser.Id)
	if len(valid) == 0 {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("sticker-no-packs"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}
	var text strings.Builder
	text.WriteString(i18n("sticker-delpack-header", map[string]any{"userName": utils.EscapeHTML(getDisplayName(ctx.EffectiveUser.FirstName, ctx.EffectiveUser.Username))}))
	text.WriteString("\n")
	buttons := make([][]gotgbot.InlineKeyboardButton, 0, len(valid))
	for i, pack := range valid {
		fmt.Fprintf(&text, "\n%d - %s", i+1, utils.EscapeHTML(pack.Title))
		buttons = append(buttons, []gotgbot.InlineKeyboardButton{{Text: fmt.Sprintf("%d", i+1), CallbackData: fmt.Sprintf("dpSel %d %d", ctx.EffectiveUser.Id, pack.ID)}})
	}
	_, _ = b.SendMessage(ctx.EffectiveChat.Id, text.String(), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: buttons}, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
	return nil
}

func delPackCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	parts := strings.Split(ctx.CallbackQuery.Data, " ")
	if len(parts) != 3 {
		return nil
	}
	ownerID, _ := strconv.ParseInt(parts[1], 10, 64)
	packID, _ := strconv.ParseInt(parts[2], 10, 64)
	if !telegram.IsCallbackOwner(ctx.CallbackQuery, ownerID) {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("denied-button-alert"), ShowAlert: true})
		return nil
	}

	packs, _ := getUserPacks(ownerID)
	var packTitle string
	for _, p := range packs {
		if p.ID == packID {
			set, err := b.GetStickerSet(p.PackName, nil)
			if err == nil && set != nil {
				packTitle = set.Title
			} else {
				packTitle = p.PackName
			}
			break
		}
	}

	chat := ctx.CallbackQuery.Message.GetChat()
	msgID := ctx.CallbackQuery.Message.GetMessageId()
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
		Text:      i18n("sticker-delpack-confirm", map[string]any{"packTitle": utils.EscapeHTML(packTitle)}),
		ChatId:    chat.Id,
		MessageId: msgID,
		ParseMode: gotgbot.ParseModeHTML,
		ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{
			{{Text: i18n("sticker-delpack-confirm-yes"), CallbackData: fmt.Sprintf("dpYes %d %d", ownerID, packID), Style: gotgbot.KeyboardButtonStyleDanger}},
			{{Text: i18n("sticker-delpack-confirm-no"), CallbackData: fmt.Sprintf("dpNo %d", ownerID)}},
		}},
	})
	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
	return nil
}

func delPackConfirmCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	parts := strings.Split(ctx.CallbackQuery.Data, " ")
	if len(parts) != 3 {
		return nil
	}
	ownerID, _ := strconv.ParseInt(parts[1], 10, 64)
	packID, _ := strconv.ParseInt(parts[2], 10, 64)
	if !telegram.IsCallbackOwner(ctx.CallbackQuery, ownerID) {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("denied-button-alert"), ShowAlert: true})
		return nil
	}

	packs, _ := getUserPacks(ownerID)
	var deletedPackName string
	for _, p := range packs {
		if p.ID == packID {
			deletedPackName = p.PackName
			break
		}
	}
	if err := deletePack(ownerID, packID); err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, ctx.CallbackQuery.From.Id, i18n, "Couldn't delete sticker pack", err)
		return nil
	}
	if deletedPackName != "" {
		_, _ = b.DeleteStickerSet(deletedPackName, nil)
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	msgID := ctx.CallbackQuery.Message.GetMessageId()
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{Text: i18n("sticker-pack-deleted"), ChatId: chat.Id, MessageId: msgID, ParseMode: gotgbot.ParseModeHTML})
	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
	return nil
}

func delPackCancelCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	parts := strings.Split(ctx.CallbackQuery.Data, " ")
	if len(parts) != 2 {
		return nil
	}
	ownerID, _ := strconv.ParseInt(parts[1], 10, 64)
	if !telegram.IsCallbackOwner(ctx.CallbackQuery, ownerID) {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("denied-button-alert"), ShowAlert: true})
		return nil
	}

	valid := validateUserPacks(b, ownerID)
	chat := ctx.CallbackQuery.Message.GetChat()
	msgID := ctx.CallbackQuery.Message.GetMessageId()

	if len(valid) == 0 {
		_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{Text: i18n("sticker-no-packs"), ChatId: chat.Id, MessageId: msgID, ParseMode: gotgbot.ParseModeHTML})
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
		return nil
	}

	var text strings.Builder
	text.WriteString(i18n("sticker-delpack-header", map[string]any{"userName": utils.EscapeHTML(getDisplayName(ctx.CallbackQuery.From.FirstName, ctx.CallbackQuery.From.Username))}))
	text.WriteString("\n")
	buttons := make([][]gotgbot.InlineKeyboardButton, 0, len(valid))
	for i, pack := range valid {
		fmt.Fprintf(&text, "\n%d - %s", i+1, utils.EscapeHTML(pack.Title))
		buttons = append(buttons, []gotgbot.InlineKeyboardButton{{Text: fmt.Sprintf("%d", i+1), CallbackData: fmt.Sprintf("dpSel %d %d", ownerID, pack.ID)}})
	}
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{Text: text.String(), ChatId: chat.Id, MessageId: msgID, ParseMode: gotgbot.ParseModeHTML, ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: buttons}})
	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
	return nil
}

func buildSwitchPackList(packs []ValidatedPack, userID int64, i18n func(string, ...map[string]any) string) (string, [][]gotgbot.InlineKeyboardButton) {
	var text strings.Builder
	var buttons [][]gotgbot.InlineKeyboardButton
	buttonIndex := 1

	for _, pack := range packs {
		if pack.StickerCount >= 120 {
			fmt.Fprintf(&text, "\nX — %s <b>%s</b>", utils.EscapeHTML(pack.Title), i18n("sticker-pack-full-mark"))
			continue
		}
		defaultMark := ""
		if pack.IsDefault {
			defaultMark = " ✓"
		}
		fmt.Fprintf(&text, "\n%d — %s%s", buttonIndex, utils.EscapeHTML(pack.Title), defaultMark)
		buttons = append(buttons, []gotgbot.InlineKeyboardButton{{
			Text:         fmt.Sprintf("%d", buttonIndex),
			CallbackData: fmt.Sprintf("switchPack %d %d", userID, pack.ID),
		}})
		buttonIndex++
	}

	buttons = append(buttons, []gotgbot.InlineKeyboardButton{
		{Text: i18n("sticker-switch-none-button"), CallbackData: fmt.Sprintf("switchNone %d", userID)},
	})

	return text.String(), buttons
}
