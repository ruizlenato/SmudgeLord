// Package stickers implements sticker pack management and the kang workflow.
package stickers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers/filters/callbackquery"

	"github.com/ruizlenato/smudgelord/internal/database/cache"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/utils"
	"github.com/ruizlenato/smudgelord/internal/utils/conversation"
)

var (
	convDispatcher *ext.Dispatcher
	convManager    *conversation.Manager
	convOnce       sync.Once
)

var errNoStickerSetName = errors.New("no available pack names found")

const (
	maxVideoStickerBytes = 256 * 1024
	defaultStickerEmoji  = "😸"
	packSyncTTL          = 10 * time.Minute
	maxPackSyncEntries   = 10000
)

var (
	packSyncMu        sync.Mutex
	packSyncedAt      = make(map[int64]time.Time)
	stickerHTTPClient = &http.Client{Timeout: 30 * time.Second}
)

func ensureConversationManager(b *gotgbot.Bot) *conversation.Manager {
	convOnce.Do(func() {
		if convDispatcher != nil {
			convManager = conversation.NewManager(b, convDispatcher)
		}
	})
	return convManager
}

func kangErrorMessage(i18n func(string, ...map[string]any) string, userID int64) (string, string) {
	errorID := utils.NewUserErrorID(userID)
	return utils.BuildErrorReportMessage(i18n, "kang-error-summary", errorID), errorID
}

func sendKangErrorMessage(b *gotgbot.Bot, chatID int64, replyTo int64, userID int64, i18n func(string, ...map[string]any) string, logMsg string, err error) {
	text, errorID := kangErrorMessage(i18n, userID)
	if logMsg != "" {
		utils.LogErrorWithID(logMsg, errorID, err, "userID", userID, "chatID", chatID)
	}

	opts := &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML}
	opts.ReplyMarkup = utils.ErrorReportKeyboard(i18n)
	if replyTo > 0 {
		opts.ReplyParameters = &gotgbot.ReplyParameters{MessageId: replyTo}
	}
	_, _ = b.SendMessage(chatID, text, opts)
}

func answerKangErrorCallback(b *gotgbot.Bot, callbackID string, userID int64, i18n func(string, ...map[string]any) string, logMsg string, err error) {
	errorID := utils.NewUserErrorID(userID)
	if logMsg != "" {
		utils.LogErrorWithID(logMsg, errorID, err, "userID", userID)
	}
	_, _ = b.AnswerCallbackQuery(callbackID, &gotgbot.AnswerCallbackQueryOpts{Text: utils.BuildErrorReportAlert(i18n, "kang-error-summary", errorID), ShowAlert: true})
}

func isPrivateStartRequiredError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "peer_id_invalid") ||
		strings.Contains(msg, "bot was blocked by the user") ||
		strings.Contains(msg, "user_is_blocked") ||
		strings.Contains(msg, "bot can't initiate conversation")
}

func sendPrivateStartRequiredMessage(b *gotgbot.Bot, chatID, userID, replyTo int64, i18n func(string, ...map[string]any) string) {
	opts := &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML}
	if replyTo > 0 {
		opts.ReplyParameters = &gotgbot.ReplyParameters{MessageId: replyTo}
	}
	if userID > 0 && chatID != userID {
		opts.EphemeralMessageParameters = &gotgbot.EphemeralMessageParameters{
			ReceiverUserId: userID,
		}
	}
	if b.User.Username != "" {
		opts.ReplyMarkup = gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{
			Text: i18n("sticker-private-start-button"), Url: fmt.Sprintf("https://t.me/%s?start=stickers", b.User.Username),
		}}}}
	}
	if _, err := b.SendMessage(chatID, i18n("sticker-private-start-required"), opts); err != nil && opts.EphemeralMessageParameters != nil {
		slog.Info("Couldn't send ephemeral message, falling back to a regular one", "ChatID", chatID, "Error", err.Error())
		opts.EphemeralMessageParameters = nil
		_, _ = b.SendMessage(chatID, i18n("sticker-private-start-required"), opts)
	}
}

func sendMigrationNotice(b *gotgbot.Bot, chatID int64, replyID int, i18n func(string, ...map[string]any) string) {
	opts := &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML}
	if replyID > 0 {
		opts.ReplyParameters = &gotgbot.ReplyParameters{MessageId: int64(replyID)}
	}
	_, _ = b.SendMessage(chatID, i18n("stickers-migration-notice"), opts)
}

func handleConversationError(b *gotgbot.Bot, ctx *ext.Context, err error, i18n func(string, ...map[string]any) string, lastPromptID int64, deletePrompt bool) error {
	if ctx.EffectiveMessage == nil {
		return nil
	}
	chatID := ctx.EffectiveMessage.Chat.Id
	var msg string
	switch {
	case errors.Is(err, conversation.ErrConversationAborted), errors.Is(err, conversation.ErrConversationCanceled):
		msg = i18n("stickers-newpack-canceled")
	case errors.Is(err, conversation.ErrConversationTimeout):
		msg = i18n("stickers-newpack-timeout")
	default:
		slog.Warn("sticker conversation failed", "error", err.Error())
		msg = i18n("stickers-migration-notice")
	}
	if deletePrompt {
		if lastPromptID > 0 {
			_, _ = b.DeleteMessage(chatID, lastPromptID, nil)
		}
		_, _ = b.SendMessage(chatID, msg, &gotgbot.SendMessageOpts{
			ParseMode: gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{
				MessageId: ctx.EffectiveMessage.MessageId,
			},
		})
	} else if lastPromptID > 0 {
		_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
			Text:      msg,
			ChatId:    chatID,
			MessageId: lastPromptID,
			ParseMode: gotgbot.ParseModeHTML,
		})
	} else {
		_, _ = b.SendMessage(chatID, msg, &gotgbot.SendMessageOpts{
			ParseMode: gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{
				MessageId: ctx.EffectiveMessage.MessageId,
			},
		})
	}
	return nil
}

func sendAnonymousAdminNotice(b *gotgbot.Bot, ctx *ext.Context) bool {
	if ctx.EffectiveSender == nil || !ctx.EffectiveSender.IsAnonymousAdmin() {
		return false
	}
	i18n := localization.Get(ctx)
	_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("stickers-anonymous-admin"), &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId, AllowSendingWithoutReply: true},
	})
	return true
}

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

	_ = syncUserPacks(b, ctx.EffectiveUser.Id)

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

func prepareStickerUpload(b *gotgbot.Bot, userID int64, fileID, stickerType, stickerAction string) (string, error) {
	file, err := b.GetFile(fileID, nil)
	if err != nil || file.FilePath == "" {
		return "", fmt.Errorf("get file metadata: %w", err)
	}
	resp, err := stickerHTTPClient.Get(b.BotClient.FileURL(b.Token, file.FilePath, nil))
	if err != nil {
		return "", fmt.Errorf("download source file: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read source file body: %w", err)
	}
	var stickerExt string
	switch stickerAction {
	case "resize":
		bodyBytes, stickerExt, err = utils.ResizeSticker(bodyBytes)
		if err != nil {
			return "", fmt.Errorf("resize sticker media: %w", err)
		}
	case "convert":
		bodyBytes, err = convertVideo(bodyBytes)
		if err != nil {
			return "", fmt.Errorf("convert video sticker media: %w", err)
		}
	}

	if stickerType == "static" && len(bodyBytes) > utils.MaxStaticStickerBytes {
		return "", fmt.Errorf("static sticker too big after processing: %d bytes (limit: %d)", len(bodyBytes), utils.MaxStaticStickerBytes)
	}
	if stickerType == "video" && len(bodyBytes) > maxVideoStickerBytes {
		return "", fmt.Errorf("video sticker too big after processing: %d bytes (limit: %d)", len(bodyBytes), maxVideoStickerBytes)
	}

	stickerFilename := normalizeStickerFilename(filepath.Base(file.FilePath), stickerAction, stickerExt)
	uploaded, err := b.UploadStickerFile(userID, gotgbot.InputFileByReader(stickerFilename, bytes.NewReader(bodyBytes)), stickerType, nil)
	if err != nil {
		return "", fmt.Errorf("uploadStickerFile (%s, %d bytes): %w", stickerType, len(bodyBytes), err)
	}
	return uploaded.FileId, nil
}

func validateUserPacks(b *gotgbot.Bot, userID int64) []ValidatedPack {
	return validateUserPacksWithSets(b, userID, nil)
}

func validateUserPacksWithSets(b *gotgbot.Bot, userID int64, knownSets map[string]*gotgbot.StickerSet) []ValidatedPack {
	packs, err := getUserPacks(userID)
	if err != nil || len(packs) == 0 {
		return nil
	}

	sets := make([]*gotgbot.StickerSet, len(packs))
	var wg sync.WaitGroup
	for i, pack := range packs {
		if set, ok := knownSets[pack.PackName]; ok {
			sets[i] = set
			continue
		}
		wg.Add(1)
		go func(idx int, name string) {
			defer wg.Done()
			if set, err := b.GetStickerSet(name, nil); err == nil {
				sets[idx] = set
			}
		}(i, pack.PackName)
	}
	wg.Wait()

	valid := make([]ValidatedPack, 0, len(packs))
	for i, pack := range packs {
		set := sets[i]
		if set == nil {
			slog.Debug("Cleaning up stale pack from database", "packName", pack.PackName, "userID", userID)
			if delErr := deletePackByName(userID, pack.PackName); delErr != nil {
				slog.Warn("Failed to delete stale pack", "packName", pack.PackName, "userID", userID, "error", delErr)
			}
			continue
		}
		valid = append(valid, ValidatedPack{StickerPack: pack, Title: set.Title, StickerCount: len(set.Stickers)})
	}
	if len(valid) == 0 {
		return nil
	}
	return valid
}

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
	knownSets := syncUserPacks(b, ctx.EffectiveUser.Id)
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
	if ctx.CallbackQuery.From.Id != ownerID {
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
	if ctx.CallbackQuery.From.Id != ownerID {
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
	if ctx.CallbackQuery.From.Id != ownerID {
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
	if ctx.CallbackQuery.From.Id != ownerID {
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
	if ctx.CallbackQuery.From.Id != ownerID {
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
	knownSets := syncUserPacks(b, ctx.EffectiveUser.Id)
	packs, _ := getUserPacks(ctx.EffectiveUser.Id)
	if len(packs) == 0 {
		packName, _ := generateStickerSetName(b, ctx.EffectiveUser.Id, 0)
		_ = createPack(ctx.EffectiveUser.Id, packName)
		packs, _ = getUserPacks(ctx.EffectiveUser.Id)
	}
	defaultPack, _ := getDefaultPack(ctx.EffectiveUser.Id)
	if len(packs) > 1 && defaultPack == nil {
		return showKangPackSelection(b, ctx, packs, knownSets, stickerAction, stickerType, fileID)
	}
	target := defaultPack
	if target == nil && len(packs) > 0 {
		target = &packs[0]
	}
	if target == nil {
		return nil
	}
	return processKangIntoPack(b, i18n, kangTarget{
		UserID:        ctx.EffectiveUser.Id,
		UserFirstName: ctx.EffectiveUser.FirstName,
		UserUsername:  ctx.EffectiveUser.Username,
		ChatID:        ctx.EffectiveMessage.Chat.Id,
		MessageID:     ctx.EffectiveMessage.MessageId,
		KnownSets:     knownSets,
	}, *target, stickerAction, stickerType, fileID, extractEmojis(ctx.EffectiveMessage.GetText(), ctx.EffectiveMessage.ReplyToMessage.Sticker)[0])
}

func showKangPackSelection(b *gotgbot.Bot, ctx *ext.Context, packs []StickerPack, knownSets map[string]*gotgbot.StickerSet, stickerAction, stickerType, fileID string) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	nameTitle := utils.EscapeHTML(getDisplayName(ctx.EffectiveUser.FirstName, ctx.EffectiveUser.Username))
	var text strings.Builder
	text.WriteString(i18n("sticker-select-pack", map[string]any{"userName": nameTitle}))
	text.WriteString("\n")
	sets := make([]*gotgbot.StickerSet, len(packs))
	var wg sync.WaitGroup
	for i, pack := range packs {
		if set, ok := knownSets[pack.PackName]; ok {
			sets[i] = set
			continue
		}
		wg.Add(1)
		go func(idx int, name string) {
			defer wg.Done()
			if set, err := b.GetStickerSet(name, nil); err == nil {
				sets[idx] = set
			}
		}(i, pack.PackName)
	}
	wg.Wait()

	buttons := make([][]gotgbot.InlineKeyboardButton, 0, len(packs))
	for i, pack := range packs {
		set := sets[i]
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
		_ = cache.SetCache(fmt.Sprintf("kang:%d:%d", ctx.EffectiveUser.Id, ctx.EffectiveMessage.MessageId), string(payload), 5*time.Minute)
	}
	_, _ = b.SendMessage(ctx.EffectiveChat.Id, text.String(), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, LinkPreviewOptions: &gotgbot.LinkPreviewOptions{IsDisabled: true}, ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: buttons}, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
	return nil
}

func kangPackCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	chat := ctx.CallbackQuery.Message.GetChat()
	listMsgID := ctx.CallbackQuery.Message.GetMessageId()
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
		Text:      i18n("stealing-sticker"),
		ChatId:    chat.Id,
		MessageId: listMsgID,
		ParseMode: gotgbot.ParseModeHTML,
	})
	parts := strings.Split(ctx.CallbackQuery.Data, " ")
	if len(parts) != 3 {
		return nil
	}
	msgID, _ := strconv.ParseInt(parts[1], 10, 64)
	packID, _ := strconv.ParseInt(parts[2], 10, 64)
	key := fmt.Sprintf("kang:%d:%d", ctx.CallbackQuery.From.Id, msgID)
	payload, err := cache.GetCache(key)
	if err != nil || payload == "" {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("sticker-kang-expired"), ShowAlert: true})
		return nil
	}
	var kd KangData
	if err := json.Unmarshal([]byte(payload), &kd); err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, ctx.CallbackQuery.From.Id, i18n, "Couldn't decode cached kang data", err)
		return nil
	}
	packs, _ := getUserPacks(ctx.CallbackQuery.From.Id)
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
	_ = processKangIntoPack(b, i18n, kangTarget{
		UserID:        from.Id,
		UserFirstName: from.FirstName,
		UserUsername:  from.Username,
		ChatID:        chat.Id,
		MessageID:     msgID,
		CallbackQuery: ctx.CallbackQuery,
	}, *target, kd.StickerAction, kd.StickerType, kd.FileID, kd.Emoji)
	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
	return nil
}

type kangTarget struct {
	UserID        int64
	UserFirstName string
	UserUsername  string
	ChatID        int64
	MessageID     int64
	CallbackQuery *gotgbot.CallbackQuery
	KnownSets     map[string]*gotgbot.StickerSet
}

func processKangIntoPack(b *gotgbot.Bot, i18n func(string, ...map[string]any) string, target kangTarget, pack StickerPack, stickerAction, stickerType, fileID, emoji string) error {
	var statusMsgID int64
	if target.CallbackQuery == nil {
		statusMsg, _ := b.SendMessage(target.ChatID, i18n("stealing-sticker"), &gotgbot.SendMessageOpts{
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
			if statusMsgID > 0 {
				_, _ = b.DeleteMessage(target.ChatID, statusMsgID, nil)
			}
			sendPrivateStartRequiredMessage(b, target.ChatID, target.UserID, target.MessageID, i18n)
			return nil
		}
		sendKangErrorMessage(b, target.ChatID, target.MessageID, target.UserID, i18n, "Couldn't upload sticker file", err)
		return nil
	}
	set := target.KnownSets[pack.PackName]
	if set == nil {
		set, _ = b.GetStickerSet(pack.PackName, nil)
	}
	if set == nil {
		title := generateStickerSetTitle(target.UserFirstName, target.UserUsername, 0)
		emoji, err = createStickerSetWithFallback(b, target.UserID, pack.PackName, title, []gotgbot.InputSticker{{Sticker: gotgbot.InputFileByID(uploadedFileID), Format: stickerType, EmojiList: []string{emoji}}}, nil)
		if err != nil {
			if isPrivateStartRequiredError(err) {
				if statusMsgID > 0 {
					_, _ = b.DeleteMessage(target.ChatID, statusMsgID, nil)
				}
				sendPrivateStartRequiredMessage(b, target.ChatID, target.UserID, target.MessageID, i18n)
				return nil
			}
			sendKangErrorMessage(b, target.ChatID, target.MessageID, target.UserID, i18n, "Couldn't create sticker set", err)
			return nil
		}
	} else {
		if len(set.Stickers) >= 120 {
			kd := KangData{StickerAction: stickerAction, StickerType: stickerType, FileID: uploadedFileID, Emoji: emoji}
			if payload, err := json.Marshal(kd); err == nil {
				_ = cache.SetCache(fmt.Sprintf("kangFull:%d:%d", target.UserID, target.MessageID), string(payload), 5*time.Minute)
			}
			_, _ = b.SendMessage(target.ChatID, i18n("sticker-pack-full", map[string]any{"packName": utils.EscapeHTML(set.Title), "stickerCount": len(set.Stickers)}), &gotgbot.SendMessageOpts{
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
				if statusMsgID > 0 {
					_, _ = b.DeleteMessage(target.ChatID, statusMsgID, nil)
				}
				sendPrivateStartRequiredMessage(b, target.ChatID, target.UserID, target.MessageID, i18n)
				return nil
			}
			sendKangErrorMessage(b, target.ChatID, target.MessageID, target.UserID, i18n, "Couldn't add sticker to set", err)
			return nil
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
			ChatId:      target.ChatID,
			MessageId:   statusMsgID,
			ParseMode:   gotgbot.ParseModeHTML,
			ReplyMarkup: markup,
		})
		return nil
	}

	_, _ = b.SendMessage(target.ChatID, text, &gotgbot.SendMessageOpts{
		ParseMode:   gotgbot.ParseModeHTML,
		ReplyMarkup: markup,
	})
	return nil
}

func createNewPackCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	parts := strings.Split(ctx.CallbackQuery.Data, " ")
	if len(parts) != 2 {
		return nil
	}
	msgID, _ := strconv.ParseInt(parts[1], 10, 64)
	userID := ctx.CallbackQuery.From.Id
	cacheKey := fmt.Sprintf("kangFull:%d:%d", userID, msgID)
	payload, err := cache.GetCache(cacheKey)
	if err != nil || payload == "" {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("sticker-kang-expired"), ShowAlert: true})
		return nil
	}
	var kd KangData
	if err := json.Unmarshal([]byte(payload), &kd); err != nil {
		answerKangErrorCallback(b, ctx.CallbackQuery.Id, userID, i18n, "Couldn't decode full-pack kang data", err)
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
			sendPrivateStartRequiredMessage(b, ctx.CallbackQuery.Message.GetChat().Id, userID, ctx.CallbackQuery.Message.GetMessageId(), i18n)
			_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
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

type ValidatedPack struct {
	StickerPack
	Title        string
	StickerCount int
}

var emojiRegex = regexp.MustCompile(`[\x{1F000}-\x{1FAFF}]|[\x{2600}-\x{27BF}]|\x{200D}|[\x{FE00}-\x{FE0F}]|[\x{E0020}-\x{E007F}]|[\x{1F1E6}-\x{1F1FF}][\x{1F1E6}-\x{1F1FF}]`)

func getDisplayName(firstName, username string) string {
	if username != "" {
		return "@" + username
	}
	return firstName
}

func requirePrivateChat(b *gotgbot.Bot, ctx *ext.Context, i18n func(string, ...map[string]any) string) bool {
	msg := ctx.EffectiveMessage
	if msg == nil {
		return false
	}
	if msg.Chat.Type == gotgbot.ChatTypePrivate {
		return true
	}
	botInfo := b.User
	if botInfo.Username == "" {
		if u, err := b.GetMe(nil); err == nil {
			botInfo = *u
		}
	}
	buttonText := i18n("start-button")
	url := fmt.Sprintf("https://t.me/%s", botInfo.Username)
	_, _ = b.SendMessage(msg.Chat.Id, i18n("sticker-private-only"), &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: msg.MessageId},
		ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{
			Text: buttonText,
			Url:  url,
		}}}},
	})
	return false
}

func extractEmojis(text string, replySticker *gotgbot.Sticker) []string {
	var emoji []string
	if text != "" {
		emoji = append(emoji, emojiRegex.FindAllString(text, -1)...)
	}
	if len(emoji) == 0 && replySticker != nil {
		replyStickerEmoji := strings.TrimSpace(replySticker.Emoji)
		if replyStickerEmoji != "" {
			emoji = append(emoji, replyStickerEmoji)
		}
	}
	if len(emoji) == 0 {
		emoji = append(emoji, defaultStickerEmoji)
	}
	return emoji
}

func isEmojiRejectedByTelegram(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "expected a Unicode emoji") ||
		strings.Contains(msg, "invalid sticker emojis")
}

func createStickerSetWithFallback(b *gotgbot.Bot, userID int64, name, title string, stickers []gotgbot.InputSticker, opts *gotgbot.CreateNewStickerSetOpts) (string, error) {
	_, err := b.CreateNewStickerSet(userID, name, title, stickers, opts)
	if err == nil || !isEmojiRejectedByTelegram(err) {
		if len(stickers) > 0 && len(stickers[0].EmojiList) > 0 {
			return stickers[0].EmojiList[0], err
		}
		return defaultStickerEmoji, err
	}
	fallback := make([]gotgbot.InputSticker, len(stickers))
	copy(fallback, stickers)
	for i := range fallback {
		fallback[i].EmojiList = []string{defaultStickerEmoji}
	}
	_, err = b.CreateNewStickerSet(userID, name, title, fallback, opts)
	return defaultStickerEmoji, err
}

func addStickerToSetWithFallback(b *gotgbot.Bot, userID int64, name string, sticker gotgbot.InputSticker, opts *gotgbot.AddStickerToSetOpts) (string, error) {
	_, err := b.AddStickerToSet(userID, name, sticker, opts)
	if err == nil || !isEmojiRejectedByTelegram(err) {
		if len(sticker.EmojiList) > 0 {
			return sticker.EmojiList[0], err
		}
		return defaultStickerEmoji, err
	}
	sticker.EmojiList = []string{defaultStickerEmoji}
	_, err = b.AddStickerToSet(userID, name, sticker, opts)
	return defaultStickerEmoji, err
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

func getStickerHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	msg := ctx.EffectiveMessage
	if msg == nil || msg.ReplyToMessage == nil || msg.ReplyToMessage.Sticker == nil {
		return nil
	}
	replySticker := msg.ReplyToMessage.Sticker
	if replySticker.IsAnimated {
		_, _ = b.SendMessage(msg.Chat.Id, localization.Get(ctx)("get-sticker-animated-not-supported"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: msg.MessageId}})
		return nil
	}
	file, err := b.GetFile(replySticker.FileId, nil)
	if err != nil || file.FilePath == "" {
		sendKangErrorMessage(b, msg.Chat.Id, msg.MessageId, msg.From.Id, localization.Get(ctx), "Couldn't get file", err)
		return nil
	}
	resp, err := stickerHTTPClient.Get(b.BotClient.FileURL(b.Token, file.FilePath, nil))
	if err != nil {
		sendKangErrorMessage(b, msg.Chat.Id, msg.MessageId, msg.From.Id, localization.Get(ctx), "Couldn't download file", err)
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		sendKangErrorMessage(b, msg.Chat.Id, msg.MessageId, msg.From.Id, localization.Get(ctx), "Couldn't read body", err)
		return nil
	}
	filename := filepath.Base(file.FilePath)
	if replySticker.IsVideo {
		if len(filename) > 4 {
			filename = fmt.Sprintf("%s.gif", filename[:len(filename)-4])
		}
	}
	caption := fmt.Sprintf("<b>Emoji: %s</b>\n<b>ID:</b> <code>%s</code>", utils.EscapeHTML(replySticker.Emoji), utils.EscapeHTML(replySticker.FileId))
	_, _ = b.SendDocument(msg.Chat.Id, gotgbot.InputFileByReader(filename, bytes.NewReader(body)), &gotgbot.SendDocumentOpts{
		Caption:   caption,
		ParseMode: gotgbot.ParseModeHTML,
	})
	return nil
}

func generateStickerSetName(b *gotgbot.Bot, userID int64, packNum int) (string, error) {
	botInfo := b.User
	if botInfo.Username == "" {
		if info, err := b.GetMe(nil); err == nil {
			botInfo = *info
		}
	}
	shortNamePrefix := "a_"
	if packNum > 0 {
		shortNamePrefix = fmt.Sprintf("a_%d_", packNum)
	}
	shortNameSuffix := fmt.Sprintf("%d_by_%s", userID, botInfo.Username)
	return shortNamePrefix + shortNameSuffix, nil
}

func generateUniqueStickerSetName(b *gotgbot.Bot, userID int64) (string, error) {
	botInfo := b.User
	if botInfo.Username == "" {
		if info, err := b.GetMe(nil); err == nil {
			botInfo = *info
		}
	}

	for i := 0; i <= maxPacks; i++ {
		packName := fmt.Sprintf("a_%d_%d_by_%s", i, userID, botInfo.Username)

		existsInDB, _ := packExists(userID, packName)
		if existsInDB {
			if _, err := b.GetStickerSet(packName, nil); err == nil {
				continue
			}
			return packName, nil
		}

		if _, err := b.GetStickerSet(packName, nil); err != nil {
			return packName, nil
		}
	}

	defaultPackName := fmt.Sprintf("a_%d_by_%s", userID, botInfo.Username)
	existsInDB, _ := packExists(userID, defaultPackName)
	if !existsInDB {
		if _, err := b.GetStickerSet(defaultPackName, nil); err != nil {
			return defaultPackName, nil
		}
	}

	return "", errNoStickerSetName
}

func syncUserPacks(b *gotgbot.Bot, userID int64) map[string]*gotgbot.StickerSet {
	now := time.Now()
	packSyncMu.Lock()
	if syncedAt, ok := packSyncedAt[userID]; ok && now.Sub(syncedAt) < packSyncTTL {
		packSyncMu.Unlock()
		return nil
	}
	packSyncMu.Unlock()

	botInfo := b.User
	if botInfo.Username == "" {
		if info, err := b.GetMe(nil); err == nil {
			botInfo = *info
		}
	}
	suffix := fmt.Sprintf("%d_by_%s", userID, botInfo.Username)
	packNames := make([]string, 0, maxPacks+1)
	packNames = append(packNames, "a_"+suffix)
	for i := 0; i < maxPacks; i++ {
		packNames = append(packNames, fmt.Sprintf("a_%d_%s", i, suffix))
	}

	dbPacks, _ := getUserPacks(userID)
	dbPackSet := make(map[string]struct{}, len(dbPacks))
	for _, pack := range dbPacks {
		dbPackSet[pack.PackName] = struct{}{}
	}

	knownSets := make(map[string]*gotgbot.StickerSet, len(dbPacks))
	var wg sync.WaitGroup
	var mu sync.Mutex

	for _, pack := range dbPacks {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			set, err := b.GetStickerSet(name, nil)
			if err != nil || set == nil {
				slog.Debug("Cleaning up stale pack from database", "packName", name, "userID", userID)
				_ = deletePackByName(userID, name)
				return
			}
			mu.Lock()
			knownSets[name] = set
			mu.Unlock()
		}(pack.PackName)
	}

	for _, packName := range packNames {
		if _, exists := dbPackSet[packName]; exists {
			continue
		}
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			set, err := b.GetStickerSet(name, nil)
			if err != nil || set == nil {
				return
			}
			mu.Lock()
			knownSets[name] = set
			if err := createPack(userID, name); err != nil {
				slog.Debug("Failed to save discovered pack to database", "PackName", name, "Error", err)
			} else {
				slog.Debug("Discovered and saved existing pack", "PackName", name)
			}
			mu.Unlock()
		}(packName)
	}

	wg.Wait()

	packSyncMu.Lock()
	if len(packSyncedAt) >= maxPackSyncEntries {
		for uid, ts := range packSyncedAt {
			if time.Since(ts) >= packSyncTTL {
				delete(packSyncedAt, uid)
			}
		}
		if len(packSyncedAt) >= maxPackSyncEntries {
			clear(packSyncedAt)
		}
	}
	packSyncedAt[userID] = time.Now()
	packSyncMu.Unlock()

	return knownSets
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

func getFileIDAndType(media *gotgbot.Message) (string, string, string) {
	if media == nil {
		return "", "", ""
	}
	switch {
	case media.Document != nil:
		fileID := media.Document.FileId
		switch {
		case strings.Contains(media.Document.MimeType, "image"):
			return "resize", "static", fileID
		case strings.Contains(media.Document.MimeType, "tgsticker"):
			return "", "animated", fileID
		case strings.Contains(media.Document.MimeType, "video"):
			return "convert", "video", fileID
		}
	case len(media.Photo) > 0:
		return "resize", "static", media.Photo[len(media.Photo)-1].FileId
	case media.Video != nil:
		return "convert", "video", media.Video.FileId
	case media.Animation != nil:
		return "convert", "video", media.Animation.FileId
	}
	if media.Sticker != nil {
		sticker := media.Sticker
		if sticker.IsAnimated {
			return "", "animated", sticker.FileId
		}
		if sticker.IsVideo {
			return "", "video", sticker.FileId
		}
		return "", "static", sticker.FileId
	}
	return "", "", ""
}

func normalizeStickerFilename(filename, stickerAction, ext string) string {
	if ext != "" {
		return strings.TrimSuffix(filename, filepath.Ext(filename)) + ext
	}
	if stickerAction == "resize" && filepath.Ext(filename) != ".webp" && filepath.Ext(filename) != ".png" {
		return strings.TrimSuffix(filename, filepath.Ext(filename)) + ".png"
	}
	if stickerAction == "convert" && filepath.Ext(filename) != ".webm" {
		return strings.TrimSuffix(filename, filepath.Ext(filename)) + ".webm"
	}
	return filename
}

func runVideoStickerFFmpeg(inputPath, outputPath, fps, bitrate, inputBSF string) (string, error) {
	args := []string{"-loglevel", "error"}
	if inputBSF != "" {
		args = append(args, "-bsf:v", inputBSF)
	}
	args = append(args,
		"-i", inputPath,
		"-t", "00:00:03",
		"-vf", fmt.Sprintf("fps=%s,scale='if(gte(iw,ih),512,-2)':'if(gt(ih,iw),512,-2)'", fps),
		"-c:v", "vp9",
		"-b:v", bitrate,
		"-preset", "ultrafast",
		"-y", "-an", "-f", "webm", outputPath,
	)

	cmd := exec.Command("ffmpeg", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	return strings.TrimSpace(stderr.String()), err
}

func convertVideo(input []byte) ([]byte, error) {
	inputFile, err := os.CreateTemp("", "Smudgeinput_*.mp4")
	if err != nil {
		return nil, err
	}
	defer inputFile.Close()
	defer os.Remove(inputFile.Name())
	if _, err := inputFile.Write(input); err != nil {
		return nil, err
	}
	tempOutput := inputFile.Name() + ".tmp.webm"
	defer os.Remove(tempOutput)

	profiles := []struct {
		fps     string
		bitrate string
	}{
		{fps: "30", bitrate: "500k"},
		{fps: "24", bitrate: "350k"},
		{fps: "20", bitrate: "280k"},
		{fps: "15", bitrate: "180k"},
		{fps: "10", bitrate: "120k"},
	}

	colorSpaceBSFs := []string{
		"h264_metadata=colour_primaries=2:transfer_characteristics=2:matrix_coefficients=2",
		"hevc_metadata=colour_primaries=2:transfer_characteristics=2:matrix_coefficients=2",
	}

	var inputBSF string
	var lastOutput []byte
	for _, profile := range profiles {
		stderr, err := runVideoStickerFFmpeg(inputFile.Name(), tempOutput, profile.fps, profile.bitrate, inputBSF)
		if err != nil && inputBSF == "" && strings.Contains(strings.ToLower(stderr), "invalid color space") {
			for _, bsf := range colorSpaceBSFs {
				if _, retryErr := runVideoStickerFFmpeg(inputFile.Name(), tempOutput, profile.fps, profile.bitrate, bsf); retryErr == nil {
					inputBSF = bsf
					stderr, err = "", nil
					break
				}
			}
		}
		if err != nil {
			if stderr != "" {
				return nil, fmt.Errorf("%w: %s", err, stderr)
			}
			return nil, err
		}

		outFile, err := os.Open(tempOutput)
		if err != nil {
			return nil, err
		}
		lastOutput, err = io.ReadAll(outFile)
		outFile.Close()
		if err != nil {
			return nil, err
		}

		if len(lastOutput) <= maxVideoStickerBytes {
			return lastOutput, nil
		}
	}

	return nil, fmt.Errorf("converted video is too big: %d bytes (limit: %d)", len(lastOutput), maxVideoStickerBytes)
}

func Load(dispatcher *ext.Dispatcher) {
	convDispatcher = dispatcher
	dispatcher.AddHandler(utils.NewDisableableCommand("getsticker", getStickerHandler))
	dispatcher.AddHandler(utils.NewDisableableCommand("kang", kangStickerHandler))
	dispatcher.AddHandler(utils.NewDisableableCommand("newpack", newPackHandler))
	dispatcher.AddHandler(utils.NewDisableableCommand("mypacks", myPacksHandler))
	dispatcher.AddHandler(utils.NewDisableableCommand("switch", switchHandler))
	dispatcher.AddHandler(utils.NewDisableableCommand("delpack", delPackHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("switchPack"), switchPackCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("switchNone"), switchNoneCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("dpSel"), delPackCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("dpYes"), delPackConfirmCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("dpNo"), delPackCancelCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("kangPack"), kangPackCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("createNewPack"), createNewPackCallback))

	utils.SaveHelp("stickers")
}
