// Package stickers implements sticker pack management and the kang workflow.
package stickers

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers/filters/callbackquery"

	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/middleware"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/telegram/conversation"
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
	errorID := telegram.NewUserErrorID(userID)
	return telegram.BuildErrorReportMessage(i18n, "kang-error-summary", errorID), errorID
}

func sendKangErrorMessage(b *gotgbot.Bot, chatID int64, replyTo int64, userID int64, i18n func(string, ...map[string]any) string, logMsg string, err error) {
	text, errorID := kangErrorMessage(i18n, userID)
	if logMsg != "" {
		telegram.LogErrorWithID(logMsg, errorID, err, "userID", userID, "chatID", chatID)
	}

	opts := &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML}
	opts.ReplyMarkup = telegram.ErrorReportKeyboard(i18n)
	if replyTo > 0 {
		opts.ReplyParameters = &gotgbot.ReplyParameters{MessageId: replyTo}
	}
	_, _ = b.SendMessage(chatID, text, opts)
}

func answerKangErrorCallback(b *gotgbot.Bot, callbackID string, userID int64, i18n func(string, ...map[string]any) string, logMsg string, err error) {
	errorID := telegram.NewUserErrorID(userID)
	if logMsg != "" {
		telegram.LogErrorWithID(logMsg, errorID, err, "userID", userID)
	}
	_, _ = b.AnswerCallbackQuery(callbackID, &gotgbot.AnswerCallbackQueryOpts{Text: telegram.BuildErrorReportAlert(i18n, "kang-error-summary", errorID), ShowAlert: true})
}

func isPrivateStartRequiredError(err error) bool {
	return telegram.ErrorContains(err,
		"peer_id_invalid",
		"bot was blocked by the user",
		"user_is_blocked",
		"bot can't initiate conversation",
	)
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
	if !telegram.IsAnonymousAdmin(ctx.EffectiveSender) {
		return false
	}
	i18n := localization.Get(ctx)
	_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("stickers-anonymous-admin"), &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId, AllowSendingWithoutReply: true},
	})
	return true
}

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
	if telegram.IsPrivateChat(&msg.Chat) {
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

func Load(dispatcher *ext.Dispatcher) {
	convDispatcher = dispatcher
	dispatcher.AddHandler(middleware.NewDisableableCommand("getsticker", getStickerHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("kang", kangStickerHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("newpack", newPackHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("mypacks", myPacksHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("switch", switchHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("delpack", delPackHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("switchPack"), switchPackCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("switchNone"), switchNoneCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("dpSel"), delPackCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("dpYes"), delPackConfirmCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("dpNo"), delPackCancelCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("kangPack"), kangPackCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("createNewPack"), createNewPackCallback))

	telegram.SaveHelp("stickers")
}
