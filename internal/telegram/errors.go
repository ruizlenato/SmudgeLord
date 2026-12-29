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
