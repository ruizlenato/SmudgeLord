package lastfm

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
)

func setUserHandler(manager *conversation.Manager, b *gotgbot.Bot, ctx *ext.Context) error {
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

	return StartSetUser(manager, b, ctx)
}

func StartSetUser(manager *conversation.Manager, b *gotgbot.Bot, ctx *ext.Context) error {
	return startSetUser(manager, b, ctx, lastFM.GetUser)
}

func startSetUser(manager *conversation.Manager, b *gotgbot.Bot, ctx *ext.Context, getUser func(context.Context, string) error) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}

	chatID := ctx.EffectiveMessage.Chat.Id
	userID := ctx.EffectiveUser.Id
	i18n := localization.Get(ctx)

	conv := manager.Start(chatID, userID, &conversation.ConversationOptions{Timeout: 5 * time.Minute})
	defer conv.End()
	conversationCtx := conv.Context()

	msgAsk, err := conv.Ask(conversationCtx, i18n("reply-with-lastfm-username"), &gotgbot.SendMessageOpts{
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

	username := strings.TrimPrefix(strings.TrimSpace(msgAsk.GetText()), "@")
	if username == "" || conversationCtx.Err() != nil {
		return nil
	}

	validationErr := getUser(conversationCtx, username)
	if conversationCtx.Err() != nil {
		return nil
	}
	if validationErr != nil {
		_, _ = b.SendMessageWithContext(conversationCtx, chatID, i18n("invalid-lastfm-username"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: msgAsk.GetMessageId()},
			ReplyMarkup:     gotgbot.ReplyKeyboardRemove{RemoveKeyboard: true},
		})
		return nil
	}

	if err := setLastFMUsername(conversationCtx, userID, username); err != nil {
		if conversationCtx.Err() == nil {
			slog.Error("Couldn't set LastFM username", "UserID", userID, "Username", username, "Error", err.Error())
		}
		return nil
	}
	_, _ = b.SendMessageWithContext(conversationCtx, chatID, i18n("lastfm-username-saved"), &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: msgAsk.GetMessageId()},
		ReplyMarkup:     gotgbot.ReplyKeyboardRemove{RemoveKeyboard: true},
	})

	return nil
}
