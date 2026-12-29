package telegram

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"
)

type EphemeralDelivery uint8

const (
	PrivateOnly EphemeralDelivery = iota
	PublicFallbackForNonPersonalContent
)

type EphemeralTarget struct {
	Chat            gotgbot.Chat
	RecipientUserID int64
	CallbackQueryID string
}

var (
	ErrInvalidEphemeralChat      = errors.New("invalid or unsupported chat for ephemeral delivery")
	ErrMissingEphemeralRecipient = errors.New("missing recipient for ephemeral delivery")
	errEphemeralRoutingOverride  = errors.New("request options cannot override ephemeral delivery routing")
)

func EphemeralTargetForMessage(msg *gotgbot.Message) EphemeralTarget {
	if msg == nil {
		return EphemeralTarget{}
	}
	target := EphemeralTarget{Chat: msg.Chat}
	if msg.SenderChat == nil && msg.From != nil && !msg.From.IsBot && msg.From.Id > 0 {
		target.RecipientUserID = msg.From.Id
	}
	return target
}

func SendPrivateStartHint(ctx context.Context, b *gotgbot.Bot, target EphemeralTarget, i18n func(string, ...map[string]any) string) {
	if !IsGroupLikeChat(target.Chat.Type) || target.Chat.Id >= 0 || target.RecipientUserID <= 0 {
		return
	}
	opts := &gotgbot.SendMessageOpts{}
	if b.User.Username != "" {
		opts.ReplyMarkup = gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{
			Text: i18n("start-button"),
			Url:  "https://t.me/" + b.User.Username,
		}}}}
	}
	_, _ = b.SendMessageWithContext(ctx, target.Chat.Id, i18n("private-start-retry"), opts)
}

func SendEphemeralText(ctx context.Context, b *gotgbot.Bot, target EphemeralTarget, delivery EphemeralDelivery, text string, opts *gotgbot.SendMessageOpts) error {
	var options gotgbot.SendMessageOpts
	if opts != nil {
		options = *opts
	}
	return sendEphemeral(ctx, target, delivery, options.RequestOpts, func(chatID int64, params *gotgbot.EphemeralMessageParameters) error {
		attempt := options
		attempt.EphemeralMessageParameters = params
		if chatID != target.Chat.Id {
			attempt.ReplyParameters = nil
			attempt.MessageThreadId = 0
			attempt.DirectMessagesTopicId = 0
			attempt.BusinessConnectionId = ""
			attempt.SuggestedPostParameters = nil
		}
		_, err := b.SendMessageWithContext(ctx, chatID, text, &attempt)
		return err
	})
}

func SendEphemeralRich(ctx context.Context, b *gotgbot.Bot, target EphemeralTarget, delivery EphemeralDelivery, message gotgbot.InputRichMessage, opts *gotgbot.SendRichMessageOpts) error {
	var options gotgbot.SendRichMessageOpts
	if opts != nil {
		options = *opts
	}
	return sendEphemeral(ctx, target, delivery, options.RequestOpts, func(chatID int64, params *gotgbot.EphemeralMessageParameters) error {
		attempt := options
		attempt.EphemeralMessageParameters = params
		if chatID != target.Chat.Id {
			attempt.ReplyParameters = nil
			attempt.MessageThreadId = 0
			attempt.DirectMessagesTopicId = 0
			attempt.BusinessConnectionId = ""
			attempt.SuggestedPostParameters = nil
		}
		_, err := b.SendRichMessageWithContext(ctx, chatID, message, &attempt)
		return err
	})
}

func sendEphemeral(ctx context.Context, target EphemeralTarget, delivery EphemeralDelivery, opts *gotgbot.RequestOpts, send func(int64, *gotgbot.EphemeralMessageParameters) error) error {
	if opts != nil {
		for _, key := range []string{
			"chat_id", "ephemeral_message_parameters", "receiver_user_id", "callback_query_id", "replace_callback_query_message",
			"reply_parameters", "message_thread_id", "direct_messages_topic_id", "business_connection_id", "suggested_post_parameters",
		} {
			if _, exists := opts.OverrideParams[key]; exists {
				return errEphemeralRoutingOverride
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	switch {
	case IsPrivateChat(&target.Chat) && target.Chat.Id > 0:
		if target.RecipientUserID != 0 && target.RecipientUserID != target.Chat.Id {
			return ErrInvalidEphemeralChat
		}
		return send(target.Chat.Id, nil)
	case IsGroupLikeChat(target.Chat.Type) && target.Chat.Id < 0:
		if target.RecipientUserID <= 0 {
			return ErrMissingEphemeralRecipient
		}
	default:
		return ErrInvalidEphemeralChat
	}
	if delivery != PublicFallbackForNonPersonalContent {
		return send(target.RecipientUserID, nil)
	}
	err := send(target.Chat.Id, &gotgbot.EphemeralMessageParameters{
		ReceiverUserId:  target.RecipientUserID,
		CallbackQueryId: target.CallbackQueryID,
	})
	if ctx.Err() != nil || !isEphemeralIncompatibility(err) {
		return err
	}
	return send(target.Chat.Id, nil)
}

func isEphemeralIncompatibility(err error) bool {
	var transportErr net.Error
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &transportErr) {
		return false
	}
	var api *gotgbot.TelegramError
	if !errors.As(err, &api) || api == nil || api.Code != http.StatusBadRequest {
		return false
	}
	description := strings.ToLower(strings.TrimSpace(api.Description))
	switch strings.TrimSpace(strings.TrimPrefix(description, "bad request:")) {
	case "unallowed message content specified",
		"ephemeral_message_not_supported",
		"ephemeral messages are not supported",
		"ephemeral messages are not supported in this chat":
		return true
	default:
		return false
	}
}
