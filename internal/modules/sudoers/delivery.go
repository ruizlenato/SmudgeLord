package sudoers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
)

const (
	announceFloodRetries     = 5
	announceDefaultFloodWait = 5 * time.Second
)

func announceFloodWait(err error) (time.Duration, bool) {
	var telegramErr *gotgbot.TelegramError
	if !errors.As(err, &telegramErr) || telegramErr.Code != http.StatusTooManyRequests {
		return 0, false
	}

	if telegramErr.ResponseParams != nil && telegramErr.ResponseParams.RetryAfter > 0 {
		return time.Duration(telegramErr.ResponseParams.RetryAfter) * time.Second, true
	}

	return announceDefaultFloodWait, true
}

func waitAnnouncement(ctx context.Context, until time.Time) error {
	if delay := time.Until(until); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func sendAnnounce(ctx context.Context, b *gotgbot.Bot, chatID int64, content announceContent, onPause func(time.Time)) (string, error) {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return "canceled", err
		}
		stage, err := sendAnnounceOnce(ctx, b, chatID, content)
		wait, limited := announceFloodWait(err)
		if !limited || attempt == announceFloodRetries {
			return stage, err
		}
		resume := time.Now().Add(wait)
		onPause(resume)
		if err := waitAnnouncement(ctx, resume); err != nil {
			return stage, err
		}
	}
}

func isPermanentAnnounceError(err error) bool {
	if err == nil {
		return false
	}
	var telegramErr *gotgbot.TelegramError
	if errors.As(err, &telegramErr) && telegramErr.Code == http.StatusForbidden {
		return true
	}
	msg := strings.ToLower(err.Error())
	permanentMarkers := []string{
		"forbidden:",
		"chat not found",
		"group chat was upgraded to a supergroup chat",
		"topic_closed",
		"chat_restricted",
		"not enough rights",
		"need administrator rights",
		"channel direct messages topic must be specified",
		"chat_write_forbidden",
		"peer_id_invalid",
		"user_is_blocked",
		"have no rights to send a message",
	}
	for _, marker := range permanentMarkers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func announceErrorCategory(err error) string {
	var api *gotgbot.TelegramError
	if !errors.As(err, &api) || api.Code >= 500 || api.Code == http.StatusRequestTimeout {
		return "delivery_unknown"
	}
	if api.Code == http.StatusTooManyRequests {
		return "rate_limited"
	}
	if isPermanentAnnounceError(err) {
		return "permanent"
	}
	return "rejected"
}

func canFallbackAnnounce(err error) bool {
	var api *gotgbot.TelegramError
	if !errors.As(err, &api) || api.Code != http.StatusBadRequest || isPermanentAnnounceError(err) {
		return false
	}
	description := strings.ToLower(api.Description)
	for _, marker := range []string{"can't parse entities", "can't parse rich message", "invalid rich message", "unsupported rich message", "rich messages are not supported", "unsupported block type"} {
		if strings.Contains(description, marker) {
			return true
		}
	}
	return false
}

func sendAnnounceOnce(ctx context.Context, b *gotgbot.Bot, chatID int64, content announceContent) (string, error) {
	if len(content.blocks) > 0 {
		_, err := b.SendRichMessageWithContext(ctx, chatID, gotgbot.InputRichMessage{Blocks: content.blocks}, &gotgbot.SendRichMessageOpts{})
		if err == nil {
			return "", nil
		}
		if !canFallbackAnnounce(err) || content.text == "" || ctx.Err() != nil {
			return "rich", err
		}

		_, classicErr := b.SendMessageWithContext(ctx, chatID, content.text, &gotgbot.SendMessageOpts{Entities: content.entities})
		if classicErr == nil {
			return "", nil
		}
		return "classic", fmt.Errorf("rich: %v | classic: %w", err, classicErr)
	}

	_, err := b.SendMessageWithContext(ctx, chatID, content.text, &gotgbot.SendMessageOpts{Entities: content.entities})
	if err == nil {
		return "", nil
	}
	return "classic", err
}
