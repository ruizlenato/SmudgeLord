package lastfm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/telegram/conversation"
)

var convManager *conversation.Manager
var convDispatcher *ext.Dispatcher
var convOnce sync.Once

func setUserHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}

	if !telegram.IsPrivateChat(&ctx.EffectiveMessage.Chat) {
		i18n := localization.Get(ctx)
		opts := &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		}
		if b.User.Username != "" {
			opts.ReplyMarkup = gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{
				Text: i18n("lastfm-private-start-button"),
				Url:  fmt.Sprintf("https://t.me/%s?start=setuser", b.User.Username),
			}}}}
		}
		_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("lastfm-private-only"), opts)
		return nil
	}

	return startSetUserConversation(b, ctx)
}

func StartSetUser(b *gotgbot.Bot, ctx *ext.Context) error {
	return startSetUserConversation(b, ctx)
}

func startSetUserConversation(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}

	convOnce.Do(func() {
		if convDispatcher != nil {
			convManager = conversation.NewManager(b, convDispatcher)
		}
	})

	if convManager == nil {
		return nil
	}

	chatID := ctx.EffectiveMessage.Chat.Id
	userID := ctx.EffectiveUser.Id
	i18n := localization.Get(ctx)

	conv := convManager.Start(chatID, userID, &conversation.ConversationOptions{Timeout: 5 * time.Minute})
	defer conv.End()

	msgAsk, err := conv.Ask(context.Background(), i18n("reply-with-lastfm-username"), &gotgbot.SendMessageOpts{
		ParseMode: gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{
			MessageId: ctx.EffectiveMessage.MessageId,
		},
		ReplyMarkup: gotgbot.ForceReply{
			ForceReply: true,
			Selective:  true,
		},
	})
	if err != nil {
		if errors.Is(err, conversation.ErrConversationTimeout) || errors.Is(err, conversation.ErrConversationCanceled) || errors.Is(err, conversation.ErrConversationAborted) {
			return nil
		}
		slog.Error("Error while asking for LastFM username", "error", err.Error())
		return nil
	}

	if msgAsk.ReplyToMessage == nil || msgAsk.ReplyToMessage.GetMessageId() != conv.GetLastMessageID() {
		_, _ = b.SendMessage(chatID, i18n("didnt-replied-with-lastfm-username"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: msgAsk.GetMessageId()},
			ReplyMarkup:     gotgbot.ReplyKeyboardRemove{RemoveKeyboard: true},
		})
		return nil
	}

	username := strings.TrimPrefix(strings.TrimSpace(msgAsk.GetText()), "@")
	if username == "" {
		return nil
	}

	if err := lastFM.GetUser(username); err != nil {
		_, _ = b.SendMessage(chatID, i18n("invalid-lastfm-username"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: msgAsk.GetMessageId()},
			ReplyMarkup:     gotgbot.ReplyKeyboardRemove{RemoveKeyboard: true},
		})
		return nil
	}

	if err := setLastFMUsername(userID, username); err != nil {
		slog.Error("Couldn't set LastFM username", "UserID", userID, "Username", username, "Error", err.Error())
		return nil
	}
	_, _ = b.SendMessage(chatID, i18n("lastfm-username-saved"), &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: msgAsk.GetMessageId()},
		ReplyMarkup:     gotgbot.ReplyKeyboardRemove{RemoveKeyboard: true},
	})

	return nil
}
