package stickers

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/database/cache"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

func kangStickerHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}
	if sendAnonymousAdminNotice(b, ctx) {
		return nil
	}
	i18n := localization.Get(ctx)
	if ctx.EffectiveMessage.ReplyToMessage == nil {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("kang-no-reply-provided"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
		return nil
	}
	stickerAction, stickerType, fileID := getFileIDAndType(ctx.EffectiveMessage.ReplyToMessage)
	if stickerType == "" {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("sticker-invalid-media-type"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}
	userID := ctx.EffectiveUser.Id
	noticeTarget := telegram.EphemeralTargetForMessage(ctx.EffectiveMessage)
	messageID := ctx.EffectiveMessage.MessageId
	knownSets, syncErr := syncUserPacks(b, userID)
	packs, err := getUserPacks(userID)
	if err != nil {
		sendKangErrorMessage(b, noticeTarget, messageID, i18n, "Couldn't get sticker packs", err)
		return nil
	}
	if len(packs) == 0 {
		if syncErr != nil {
			sendKangErrorMessage(b, noticeTarget, messageID, i18n, "Couldn't sync sticker packs", syncErr)
			return nil
		}
		names, err := stickerSetCandidates(b, userID)
		if err != nil {
			sendKangErrorMessage(b, noticeTarget, messageID, i18n, "Couldn't generate sticker set name", err)
			return nil
		}
		packs = append(packs, StickerPack{UserID: userID, PackName: names[0]})
	}
	var target *StickerPack
	for i := range packs {
		if packs[i].IsDefault {
			target = &packs[i]
			break
		}
	}
	if len(packs) > 1 && target == nil {
		return showKangPackSelection(b, ctx, packs, knownSets, stickerAction, stickerType, fileID)
	}
	if target == nil {
		target = &packs[0]
	}
	return processKangIntoPack(b, i18n, kangTarget{
		UserID:        userID,
		UserFirstName: ctx.EffectiveUser.FirstName,
		UserUsername:  ctx.EffectiveUser.Username,
		NoticeTarget:  noticeTarget,
		MessageID:     messageID,
		KnownSets:     knownSets,
	}, *target, stickerAction, stickerType, fileID, extractEmojis(ctx.EffectiveMessage.GetText(), ctx.EffectiveMessage.ReplyToMessage.Sticker)[0])
}

func showKangPackSelection(b *gotgbot.Bot, ctx *ext.Context, packs []StickerPack, knownSets map[string]stickerSetLookup, stickerAction, stickerType, fileID string) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	nameTitle := utils.EscapeHTML(getDisplayName(ctx.EffectiveUser.FirstName, ctx.EffectiveUser.Username))
	var text strings.Builder
	text.WriteString(i18n("sticker-select-pack", map[string]any{"userName": nameTitle}))
	text.WriteString("\n")
	sets := lookupStickerSets(b, stickerPackNames(packs), knownSets)

	buttons := make([][]gotgbot.InlineKeyboardButton, 0, len(packs))
	for i, pack := range packs {
		set := sets[pack.PackName].set
		if set == nil {
			continue
		}
		if len(set.Stickers) >= 120 {
			fmt.Fprintf(&text, "\nX - <a href='t.me/addstickers/%s'>%s</a> <b>%s</b>", pack.PackName, utils.EscapeHTML(set.Title), i18n("sticker-pack-full-mark"))
			continue
		}
		fmt.Fprintf(&text, "\n%d - <a href='t.me/addstickers/%s'>%s</a>", i+1, pack.PackName, utils.EscapeHTML(set.Title))
		buttons = append(buttons, []gotgbot.InlineKeyboardButton{{Text: fmt.Sprintf("%d", i+1), CallbackData: fmt.Sprintf("kangPack %d %d", ctx.EffectiveMessage.MessageId, pack.ID)}})
	}
	kd := KangData{StickerAction: stickerAction, StickerType: stickerType, FileID: fileID, Emoji: extractEmojis(ctx.EffectiveMessage.GetText(), ctx.EffectiveMessage.ReplyToMessage.Sticker)[0]}
	if payload, err := json.Marshal(kd); err == nil {
		_ = cache.SetCache(kangCacheKey("kang", ctx.EffectiveChat.Id, ctx.EffectiveUser.Id, ctx.EffectiveMessage.MessageId), string(payload), 5*time.Minute)
	}
	_, _ = b.SendMessage(ctx.EffectiveChat.Id, text.String(), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, LinkPreviewOptions: &gotgbot.LinkPreviewOptions{IsDisabled: true}, ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: buttons}, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
	return nil
}

func kangCacheKey(kind string, chatID, userID, messageID int64) string {
	return fmt.Sprintf("%s:%d:%d:%d", kind, chatID, userID, messageID)
}

func kangPackCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil || ctx.CallbackQuery.From.Id <= 0 || ctx.CallbackQuery.From.IsBot {
		return nil
	}
	i18n := localization.Get(ctx)
	chat := ctx.CallbackQuery.Message.GetChat()
	parts := strings.Split(ctx.CallbackQuery.Data, " ")
	if len(parts) != 3 || parts[0] != "kangPack" {
		return nil
	}
	msgID, msgErr := strconv.ParseInt(parts[1], 10, 64)
	packID, packErr := strconv.ParseInt(parts[2], 10, 64)
	if msgErr != nil || packErr != nil || msgID <= 0 || packID <= 0 {
		return nil
	}
	key := kangCacheKey("kang", chat.Id, ctx.CallbackQuery.From.Id, msgID)
	payload, found, err := cache.Lookup(key)
	if err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, ctx.CallbackQuery.From.Id, i18n, "Couldn't read cached kang data", err)
		return nil
	}
	if !found {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("sticker-kang-expired"), ShowAlert: true})
		return nil
	}
	var kd KangData
	if err := json.Unmarshal([]byte(payload), &kd); err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, ctx.CallbackQuery.From.Id, i18n, "Couldn't decode cached kang data", err)
		return nil
	}
	packs, err := getUserPacks(ctx.CallbackQuery.From.Id)
	if err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, ctx.CallbackQuery.From.Id, i18n, "Couldn't load sticker packs", err)
		return nil
	}
	var target *StickerPack
	for _, p := range packs {
		if p.ID == packID {
			target = &p
			break
		}
	}
	if target == nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, ctx.CallbackQuery.From.Id, i18n, "Couldn't find selected sticker pack", nil)
		return nil
	}
	from := ctx.CallbackQuery.From
	return processKangIntoPack(b, i18n, kangTarget{
		UserID:        from.Id,
		UserFirstName: from.FirstName,
		UserUsername:  from.Username,
		NoticeTarget:  telegram.EphemeralTarget{Chat: chat, RecipientUserID: from.Id},
		MessageID:     msgID,
		CallbackQuery: ctx.CallbackQuery,
	}, *target, kd.StickerAction, kd.StickerType, kd.FileID, kd.Emoji)
}

type kangTarget struct {
	UserID        int64
	UserFirstName string
	UserUsername  string
	NoticeTarget  telegram.EphemeralTarget
	MessageID     int64
	CallbackQuery *gotgbot.CallbackQuery
	KnownSets     map[string]stickerSetLookup
}

func processKangIntoPack(b *gotgbot.Bot, i18n func(string, ...map[string]any) string, target kangTarget, pack StickerPack, stickerAction, stickerType, fileID, emoji string) error {
	chatID := target.NoticeTarget.Chat.Id
	var callbackAnswer *gotgbot.AnswerCallbackQueryOpts
	if target.CallbackQuery != nil {
		defer func() { _, _ = b.AnswerCallbackQuery(target.CallbackQuery.Id, callbackAnswer) }()
	}
	var statusMsgID int64
	reportPrivateStartRequired := func() {
		if target.CallbackQuery != nil {
			callbackAnswer = privateStartRequiredAlert(i18n)
			return
		}
		if statusMsgID > 0 {
			_, _ = b.DeleteMessage(chatID, statusMsgID, nil)
		}
		sendPrivateStartRequiredMessage(b, target.NoticeTarget, target.MessageID, i18n)
	}
	lookup := lookupStickerSet(b, pack.PackName, target.KnownSets)
	if lookup.err != nil {
		sendKangErrorMessage(b, target.NoticeTarget, target.MessageID, i18n, "Couldn't get sticker set", lookup.err)
		return nil
	}
	set := lookup.set

	if target.CallbackQuery == nil {
		statusMsg, _ := b.SendMessage(chatID, i18n("stealing-sticker"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: target.MessageID},
		})
		if statusMsg != nil {
			statusMsgID = statusMsg.MessageId
		}
	}

	uploadedFileID, err := prepareStickerUpload(b, target.UserID, fileID, stickerType, stickerAction)
	if err != nil {
		if isPrivateStartRequiredError(err) {
			reportPrivateStartRequired()
			return nil
		}
		sendKangErrorMessage(b, target.NoticeTarget, target.MessageID, i18n, "Couldn't upload sticker file", err)
		return nil
	}
	if set == nil {
		title := generateStickerSetTitle(target.UserFirstName, target.UserUsername, 0)
		emoji, err = createStickerSetWithFallback(b, target.UserID, pack.PackName, title, []gotgbot.InputSticker{{Sticker: gotgbot.InputFileByID(uploadedFileID), Format: stickerType, EmojiList: []string{emoji}}}, nil)
		if err != nil {
			if isPrivateStartRequiredError(err) {
				reportPrivateStartRequired()
				return nil
			}
			sendKangErrorMessage(b, target.NoticeTarget, target.MessageID, i18n, "Couldn't create sticker set", err)
			return nil
		}
	} else {
		if len(set.Stickers) >= 120 {
			kd := KangData{StickerAction: stickerAction, StickerType: stickerType, FileID: uploadedFileID, Emoji: emoji}
			if payload, err := json.Marshal(kd); err == nil {
				_ = cache.SetCache(kangCacheKey("kangFull", chatID, target.UserID, target.MessageID), string(payload), 5*time.Minute)
			}
			_, _ = b.SendMessage(chatID, i18n("sticker-pack-full", map[string]any{"packName": utils.EscapeHTML(set.Title), "stickerCount": len(set.Stickers)}), &gotgbot.SendMessageOpts{
				ParseMode: gotgbot.ParseModeHTML,
				ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{
					Text: i18n("sticker-create-new-pack-button"), CallbackData: fmt.Sprintf("createNewPack %d", target.MessageID),
				}}}},
			})
			return nil
		}
		emoji, err = addStickerToSetWithFallback(b, target.UserID, pack.PackName, gotgbot.InputSticker{Sticker: gotgbot.InputFileByID(uploadedFileID), Format: stickerType, EmojiList: []string{emoji}}, nil)
		if err != nil {
			if isPrivateStartRequiredError(err) {
				reportPrivateStartRequired()
				return nil
			}
			sendKangErrorMessage(b, target.NoticeTarget, target.MessageID, i18n, "Couldn't add sticker to set", err)
			return nil
		}
	}
	if pack.ID == 0 {
		if err := createPack(target.UserID, pack.PackName); err != nil {
			slog.Error("Couldn't save pack to database", "error", err)
		}
	}
	text := i18n("sticker-stoled", map[string]any{"emoji": utils.EscapeHTML(emoji)})
	markup := gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{
		Text: i18n("sticker-stoled-button"), Url: "https://t.me/addstickers/" + pack.PackName,
	}}}}

	if target.CallbackQuery != nil && target.CallbackQuery.Message != nil {
		chat := target.CallbackQuery.Message.GetChat()
		msgID := target.CallbackQuery.Message.GetMessageId()
		_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
			Text:        text,
			ChatId:      chat.Id,
			MessageId:   msgID,
			ParseMode:   gotgbot.ParseModeHTML,
			ReplyMarkup: markup,
		})
		return nil
	}

	if statusMsgID > 0 {
		_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
			Text:        text,
			ChatId:      chatID,
			MessageId:   statusMsgID,
			ParseMode:   gotgbot.ParseModeHTML,
			ReplyMarkup: markup,
		})
		return nil
	}

	_, _ = b.SendMessage(chatID, text, &gotgbot.SendMessageOpts{
		ParseMode:   gotgbot.ParseModeHTML,
		ReplyMarkup: markup,
	})
	return nil
}

func createNewPackCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil || ctx.CallbackQuery.From.Id <= 0 || ctx.CallbackQuery.From.IsBot {
		return nil
	}
	i18n := localization.Get(ctx)
	parts := strings.Split(ctx.CallbackQuery.Data, " ")
	if len(parts) != 2 || parts[0] != "createNewPack" {
		return nil
	}
	msgID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || msgID <= 0 {
		return nil
	}
	userID := ctx.CallbackQuery.From.Id
	cacheKey := kangCacheKey("kangFull", ctx.CallbackQuery.Message.GetChat().Id, userID, msgID)
	payload, found, err := cache.Lookup(cacheKey)
	if err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, userID, i18n, "Couldn't read full-pack kang data", err)
		return nil
	}
	if !found {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("sticker-kang-expired"), ShowAlert: true})
		return nil
	}
	var kd KangData
	if err := json.Unmarshal([]byte(payload), &kd); err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, userID, i18n, "Couldn't decode full-pack kang data", err)
		return nil
	}
	if _, err := syncUserPacks(b, userID); err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, userID, i18n, "Couldn't sync sticker packs", err)
		return nil
	}
	count, err := getUserPacksCount(userID)
	if err != nil || count >= maxPacks {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("sticker-max-packs-reached", map[string]any{"maxPacks": maxPacks}), ShowAlert: true})
		return nil
	}

	packName, err := generateUniqueStickerSetName(b, userID)
	if err != nil {
		if errors.Is(err, errNoStickerSetName) {
			_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("sticker-max-packs-reached", map[string]any{"maxPacks": maxPacks}), ShowAlert: true})
			return nil
		}
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, userID, i18n, "Couldn't find available sticker set name", err)
		return nil
	}

	packTitle := generateStickerSetTitle(ctx.CallbackQuery.From.FirstName, ctx.CallbackQuery.From.Username, count)
	emoji := kd.Emoji
	if emoji == "" {
		emoji = defaultStickerEmoji
	}

	_, err = createStickerSetWithFallback(b, userID, packName, packTitle, []gotgbot.InputSticker{{Sticker: gotgbot.InputFileByID(kd.FileID), Format: kd.StickerType, EmojiList: []string{emoji}}}, nil)
	if err != nil {
		if isPrivateStartRequiredError(err) {
			_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, privateStartRequiredAlert(i18n))
			return nil
		}
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, userID, i18n, "Couldn't create sticker set from callback", err)
		return nil
	}
	if err := createPack(userID, packName); err != nil {
		slog.Error("Couldn't save pack to database", "error", err)
	}
	_ = cache.DeleteCache(cacheKey)
	chat := ctx.CallbackQuery.Message.GetChat()
	msg := ctx.CallbackQuery.Message.GetMessageId()
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
		Text:      i18n("sticker-pack-created", map[string]any{"packTitle": utils.EscapeHTML(packTitle), "packNum": count + 1}),
		ChatId:    chat.Id,
		MessageId: msg,
		ParseMode: gotgbot.ParseModeHTML,
		ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{
			Text: i18n("sticker-newpack-button"), Url: "https://t.me/addstickers/" + packName,
		}}}},
	})
	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
	return nil
}

type KangData struct {
	StickerAction string `json:"a"`
	StickerType   string `json:"t"`
	FileID        string `json:"f"`
	Emoji         string `json:"e"`
}
