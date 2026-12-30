package telegram

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"
)

var floodWaitRetry = regexp.MustCompile(`retry after (\d+)`)

func FloodWaitSeconds(err error) (int64, bool) {
	var api *gotgbot.TelegramError
	if !errors.As(err, &api) || api.Code != http.StatusTooManyRequests {
		return 0, false
	}
	if api.ResponseParams != nil && api.ResponseParams.RetryAfter > 0 {
		return api.ResponseParams.RetryAfter, true
	}
	return 0, true
}

func ParseFloodWaitText(err error) (int, bool) {
	if err == nil {
		return 0, false
	}
	message := err.Error()
	if !strings.Contains(strings.ToLower(message), "too many requests") {
		return 0, false
	}
	matches := floodWaitRetry.FindStringSubmatch(message)
	if len(matches) < 2 {
		return 0, false
	}
	seconds, parseErr := strconv.Atoi(matches[1])
	if parseErr != nil {
		return 0, false
	}
	return seconds, true
}

func IsForbidden(err error) bool {
	var api *gotgbot.TelegramError
	return (errors.As(err, &api) && api.Code == http.StatusForbidden) || ErrorContains(err, "forbidden:")
}

func IsCannotSendToChat(err error) bool {
	return IsForbidden(err) || ErrorContains(err,
		"not enough rights",
		"have no rights to send",
		"chat_write_forbidden",
		"chat_restricted",
		"topic_closed",
		"need administrator rights",
		"chat not found",
		"bot was kicked",
		"bot is not a member",
		"bot was blocked by the user",
		"group chat was deleted",
		"group chat was upgraded to a supergroup chat",
		"channel direct messages topic must be specified",
		"peer_id_invalid",
		"user_is_blocked",
		"user is deactivated",
	)
}

func IsRejectedFileID(err error) bool {
	return ErrorContains(err,
		"wrong file identifier",
		"wrong remote file identifier",
		"invalid file id",
		"file_id_invalid",
		"file_reference_expired",
		"file reference expired",
	)
}

func ErrorContains(err error, markers ...string) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, marker := range markers {
		if strings.Contains(message, strings.ToLower(marker)) {
			return true
		}
	}
	return false
}
