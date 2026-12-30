package downloader

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/telegram"
)

type MediaErrorKind uint8

const (
	MediaErrorUnknown MediaErrorKind = iota
	MediaErrorCanceled
	MediaErrorTimeout
	MediaErrorTooLarge
	MediaErrorDiskSpace
	MediaErrorAuth
	MediaErrorRateLimit
	MediaErrorUnsupported
	MediaErrorPrivate
)

var (
	ErrUnsupportedMedia = errors.New("unsupported media")
	ErrPrivateMedia     = errors.New("private media")
)

type HTTPStatusError struct {
	Code int
	URL  string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("unexpected HTTP status %d for %s", e.Code, e.URL)
}

func ClassifyMediaError(err error) MediaErrorKind {
	var size *FileTooLargeError
	var disk *DiskSpaceError
	switch {
	case errors.Is(err, context.Canceled):
		return MediaErrorCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return MediaErrorTimeout
	case errors.As(err, &disk):
		return MediaErrorDiskSpace
	case errors.As(err, &size):
		return MediaErrorTooLarge
	case errors.Is(err, ErrUnsupportedMedia):
		return MediaErrorUnsupported
	case errors.Is(err, ErrPrivateMedia):
		return MediaErrorPrivate
	}
	if _, ok := telegram.FloodWaitSeconds(err); ok {
		return MediaErrorRateLimit
	}
	var status *HTTPStatusError
	var api *gotgbot.TelegramError
	switch {
	case errors.As(err, &status):
		return ClassifyMediaHTTPStatus(status.Code)
	case errors.As(err, &api):
		return ClassifyMediaHTTPStatus(api.Code)
	case telegram.IsForbidden(err):
		return MediaErrorAuth
	}
	if _, ok := telegram.ParseFloodWaitText(err); ok {
		return MediaErrorRateLimit
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return MediaErrorTimeout
	}
	return MediaErrorUnknown
}

func ClassifyMediaHTTPStatus(code int) MediaErrorKind {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return MediaErrorAuth
	case http.StatusTooManyRequests:
		return MediaErrorRateLimit
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return MediaErrorTimeout
	case http.StatusRequestEntityTooLarge:
		return MediaErrorTooLarge
	case http.StatusUnsupportedMediaType:
		return MediaErrorUnsupported
	default:
		return MediaErrorUnknown
	}
}

func NewErrorPostInfo(id string, err error) PostInfo {
	post := PostInfo{ID: id, Err: err}
	switch ClassifyMediaError(err) {
	case MediaErrorDiskSpace:
		post.Status = PostUnavailable
		post.UnavailableReason = "disk-space"
	case MediaErrorTooLarge:
		post.Status = PostTooLarge
		var size *FileTooLargeError
		if errors.As(err, &size) {
			post.FileTooLargeSize = size.Size
			post.FileTooLargeAlternativeSize = size.AlternativeSize
		}
	case MediaErrorPrivate:
		post.Status = PostUnavailable
		post.UnavailableReason = "private"
	}
	return post
}
