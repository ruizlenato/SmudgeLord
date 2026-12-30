package medias

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"mime/multipart"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/metrics"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/telegram"
)

func isIgnorableMediaSendError(err error) bool {
	return telegram.ErrorContains(err,
		"not enough rights to send videos to the chat",
		"not enough rights to send photos to the chat",
		"message to be replied not found",
		"topic_closed",
		"topic_deleted",
	)
}

func isTransientNetworkError(err error) bool {
	if err == nil {
		return false
	}
	switch downloader.ClassifyMediaError(err) {
	case downloader.MediaErrorCanceled, downloader.MediaErrorAuth, downloader.MediaErrorRateLimit, downloader.MediaErrorTooLarge, downloader.MediaErrorDiskSpace, downloader.MediaErrorUnsupported, downloader.MediaErrorPrivate:
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return telegram.ErrorContains(err,
		"eof",
		"connection reset",
		"broken pipe",
		"timeout",
		"deadline exceeded",
		"connection refused",
		"unexpected eof",
		"use of closed network connection",
		"bad gateway",
		"service unavailable",
		"gateway timeout",
	)
}

func openLinkKeyboard(text, url string) gotgbot.InlineKeyboardMarkup {
	return gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{Text: text, Url: url}}}}
}
func sendSingleMedia(
	b *gotgbot.Bot,
	ctx *ext.Context,
	media gotgbot.InputMedia,
	url string,
	buttonText string,
) (*gotgbot.Message, error) {
	if ctx.EffectiveMessage == nil {
		return nil, fmt.Errorf("missing effective message")
	}
	keyboard := openLinkKeyboard(buttonText, url)
	replyParams := &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}
	switch v := media.(type) {
	case *gotgbot.InputMediaPhoto:
		return b.SendPhotoWithContext(context.Background(), ctx.EffectiveMessage.Chat.Id, v.Media, &gotgbot.SendPhotoOpts{
			Caption:               v.Caption,
			ParseMode:             v.ParseMode,
			ShowCaptionAboveMedia: v.ShowCaptionAboveMedia,
			ReplyParameters:       replyParams,
			ReplyMarkup:           &keyboard,
		})
	case *gotgbot.InputMediaVideo:
		return b.SendVideoWithContext(context.Background(), ctx.EffectiveMessage.Chat.Id, v.Media, &gotgbot.SendVideoOpts{
			Caption:               v.Caption,
			ParseMode:             v.ParseMode,
			ShowCaptionAboveMedia: v.ShowCaptionAboveMedia,
			Width:                 v.Width,
			Height:                v.Height,
			Duration:              v.Duration,
			SupportsStreaming:     v.SupportsStreaming,
			Thumbnail:             v.Thumbnail,
			ReplyParameters:       replyParams,
			ReplyMarkup:           &keyboard,
		})
	default:
		return nil, fmt.Errorf("%w type: %T", downloader.ErrUnsupportedMedia, media)
	}
}

func sendWithReusableMedia[T any](
	b *gotgbot.Bot,
	msg *gotgbot.Message,
	cost int,
	showChatAction bool,
	allowFallback bool,
	original T,
	reuse func() (T, bool),
	send func(T) ([]gotgbot.Message, error),
) ([]gotgbot.Message, error) {
	var reusedErr error
	wait := func() {
		waitForMediaSendSlot(msg.Chat.Id, telegram.IsGroupLikeChat(msg.Chat.Type), cost)
		waitForGlobalSlot()
	}
	chatAction := func() {
		if _, err := b.SendChatActionWithContext(context.Background(), msg.Chat.Id, chatActionUploadDoc, nil); err != nil {
			slog.Debug("failed to send chat action", "error", err)
		}
	}
	wait()
	reused, available := reuse()
	if !available && showChatAction {
		chatAction()
		showChatAction = false
		reused, available = reuse()
	}
	if available {
		sent, err := send(reused)
		if err == nil && len(sent) == cost {
			metrics.RecordReuse()
		}
		if !allowFallback || len(sent) > 0 || !telegram.IsRejectedFileID(err) {
			return sent, err
		}
		reusedErr = err
		wait()
		if showChatAction {
			chatAction()
		}
	}
	sent, err := send(original)
	if reusedErr != nil && err != nil {
		err = errors.Join(reusedErr, err)
	}
	return sent, err
}

func sendMediaBatch(
	b *gotgbot.Bot,
	ctx *ext.Context,
	postInfo downloader.PostInfo,
	url string,
	i18n func(string, ...map[string]any) string,
) ([]gotgbot.Message, error) {
	setMediaCaption(postInfo.Medias[0], postInfo.Caption)
	if len(postInfo.Medias) == 1 {
		buttonText := i18n("open-link", map[string]any{"service": postInfo.Service})
		wrote, err := sendSingleMedia(b, ctx, postInfo.Medias[0], url, buttonText)
		if wrote == nil {
			if err == nil {
				err = errors.New("missing sent media message")
			}
			return nil, err
		}
		return []gotgbot.Message{*wrote}, err
	}
	normalizeShowCaptionAboveMedia(postInfo.Medias)
	return b.SendMediaGroupWithContext(context.Background(), ctx.EffectiveMessage.Chat.Id, postInfo.Medias, &gotgbot.SendMediaGroupOpts{
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
	})
}

type richMessageWithAttach struct {
	gotgbot.InputRichMessage
}

func (v richMessageWithAttach) Attach(mediaName string, w *multipart.Writer) error {
	for idx, m := range v.Media {
		if m.Media == nil {
			continue
		}
		if err := m.Media.Attach(fmt.Sprintf("%s_%d", mediaName, idx), w); err != nil {
			return fmt.Errorf("failed to attach rich message media: %w", err)
		}
	}
	return nil
}

func (f *downloadFlight) sendAsArticle(
	b *gotgbot.Bot,
	ctx *ext.Context,
	postInfo downloader.PostInfo,
	url string,
	i18n func(string, ...map[string]any) string,
) ([]gotgbot.Message, error) {
	if ctx.EffectiveMessage == nil {
		return nil, errMissingDeliveryMessage
	}
	chatID := ctx.EffectiveMessage.Chat.Id

	articleHTML := truncateArticleHTML(postInfo.Article.HTML)
	mediaList := postInfo.Article.Media

	const maxRichMessageMedia = 50
	if len(mediaList) > maxRichMessageMedia {
		return nil, fmt.Errorf("too many media for rich message: %d", len(mediaList))
	}

	buttonText := i18n("open-link", map[string]any{"service": postInfo.Service})
	keyboard := openLinkKeyboard(buttonText, url)

	return sendWithReusableMedia(b, ctx.EffectiveMessage, 1, len(mediaList) > 0 && !isCachedRichMedia(mediaList), true, mediaList,
		func() ([]gotgbot.InputRichMessageMedia, bool) { return f.reuseArticle(mediaList) },
		func(media []gotgbot.InputRichMessageMedia) ([]gotgbot.Message, error) {
			raw, err := b.RequestWithContext(context.Background(), "sendRichMessage", map[string]any{
				"chat_id": chatID,
				"rich_message": richMessageWithAttach{InputRichMessage: gotgbot.InputRichMessage{
					Html:  articleHTML,
					Media: media,
				}},
				"reply_parameters": &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
				"reply_markup":     &keyboard,
			}, nil)
			if err != nil {
				return nil, err
			}
			var msg gotgbot.Message
			if err := json.Unmarshal(raw, &msg); err != nil {
				return nil, err
			}
			if msg.MessageId == 0 {
				return nil, errors.New("missing sent article message ID")
			}
			return []gotgbot.Message{msg}, nil
		})
}

const maxArticleRunes = 32768

func truncateArticleHTML(s string) string {
	if utf8.RuneCountInString(s) <= maxArticleRunes {
		return s
	}
	runes := []rune(s)
	truncated := string(runes[:maxArticleRunes])
	if i := strings.LastIndex(truncated, "<"); i >= 0 {
		if strings.IndexByte(truncated[i:], '>') < 0 {
			truncated = truncated[:i]
		}
	}
	return truncated
}

func deleteLinkMessageIfEnabled(b *gotgbot.Bot, chat gotgbot.Chat, messageID int64) {
	if messageID <= 0 || !telegram.IsGroupLikeChat(chat.Type) || !getMediasDeleteLink(chat.Id) {
		return
	}
	if _, err := b.DeleteMessageWithContext(context.Background(), chat.Id, messageID, nil); err != nil {
		slog.Debug("Couldn't delete link message", "ChatID", chat.Id, "MessageID", messageID, "Error", err.Error())
	}
}

type DeliveryStatus uint8

const (
	DeliveryFailed DeliveryStatus = iota
	DeliveryComplete
	DeliveryPartial
	DeliverySkipped
)

type DeliveryResult struct {
	Status   DeliveryStatus
	Messages []gotgbot.Message
	Err      error
}

func (result DeliveryResult) Complete() bool {
	return result.Status == DeliveryComplete && len(result.Messages) > 0 && result.Err == nil
}

func undeliverablePost(post downloader.PostInfo) DeliveryResult {
	status := DeliverySkipped
	if post.Status == downloader.PostFailed {
		status = DeliveryFailed
	}
	return DeliveryResult{Status: status, Err: post.Err}
}

var errMissingDeliveryMessage = errors.New("missing effective message")

func (f *downloadFlight) sendMedia(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, url string, i18n func(string, ...map[string]any) string, showCaption bool) (result DeliveryResult) {
	defer func() {
		switch result.Status {
		case DeliveryComplete:
			metrics.RecordDelivery(metrics.Complete)
		case DeliveryPartial:
			metrics.RecordDelivery(metrics.Partial)
		case DeliverySkipped:
			metrics.RecordDelivery(metrics.Skipped)
		default:
			metrics.RecordDelivery(metrics.Failed)
		}
	}()
	if ctx == nil || ctx.EffectiveMessage == nil {
		return DeliveryResult{Err: errMissingDeliveryMessage}
	}
	postInfo = postInfo.Normalized()
	if !postInfo.Deliverable() {
		return undeliverablePost(postInfo)
	}
	msg := ctx.EffectiveMessage
	delivery := postInfo
	result.Err = postInfo.Err
	var sendErr error
	sentAsArticle := false
	if len(postInfo.Medias) > 0 && !telegram.IsPrivateChat(&msg.Chat) && !showCaption {
		text := i18n("open-link", map[string]any{"service": postInfo.Service})
		delivery.Caption = fmt.Sprintf("<a href='%s'>🔗 %s</a>", html.EscapeString(url), html.EscapeString(text))
	} else if postInfo.Article != nil {
		result.Messages, sendErr = f.sendAsArticle(b, ctx, delivery, url, i18n)
		if sendErr == nil && len(result.Messages) != 1 {
			sendErr = fmt.Errorf("expected one article message, got %d", len(result.Messages))
		}
		sentAsArticle = len(result.Messages) > 0
	}

	if !sentAsArticle && len(delivery.Medias) > 0 && !errors.Is(sendErr, context.Canceled) {
		if sendErr != nil {
			slog.Warn("Couldn't send media as article, falling back to traditional send", "postUrl", url, "error", sendErr)
		}
		var batchErr error
		result.Messages, batchErr = f.sendMediaBatches(b, ctx, delivery, url, i18n)
		if batchErr == nil && (postInfo.Article == nil || len(postInfo.Article.Media) <= len(postInfo.Medias)) {
			sendErr = nil
		} else {
			sendErr = errors.Join(sendErr, batchErr)
		}
	}
	result.Err = errors.Join(result.Err, sendErr)
	if len(result.Messages) > 0 {
		result.Status = DeliveryPartial
		if result.Err == nil && postInfo.Status == downloader.PostReady {
			result.Status = DeliveryComplete
		}
	}
	if result.Complete() {
		delivered, cacheable := f.publishDelivery(postInfo, result.Messages, sentAsArticle)
		deleteLinkMessageIfEnabled(b, msg.Chat, msg.MessageId)
		if cacheable {
			if err := downloader.SetMediaCache(delivered, postInfo); err != nil && !errors.Is(err, downloader.ErrNoCacheableMedia) {
				slog.Error("Couldn't set media cache", "error", err)
			}
		}
	}
	return result
}

func (f *downloadFlight) sendMediaBatches(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, url string, i18n func(string, ...map[string]any) string) ([]gotgbot.Message, error) {
	if ctx == nil || ctx.EffectiveMessage == nil {
		return nil, errMissingDeliveryMessage
	}
	const maxSendRetries = 3
	var allSent []gotgbot.Message
	var batchErrors []error
	for i := 0; i < len(postInfo.Medias); i += 10 {
		if err := lifecycle.ShutdownContext().Err(); err != nil {
			batchErrors = append(batchErrors, err)
			break
		}
		end := min(i+10, len(postInfo.Medias))
		batch := postInfo
		batch.Medias = make([]gotgbot.InputMedia, end-i)
		for j, media := range postInfo.Medias[i:end] {
			switch item := media.(type) {
			case *gotgbot.InputMediaPhoto:
				local := *item
				normalizeMediaPhoto(&local, false)
				media = &local
			case *gotgbot.InputMediaVideo:
				local := *item
				media = &local
			}
			batch.Medias[j] = media
		}
		if i > 0 {
			batch.Caption = ""
		}

		rewindMediaBatch(batch.Medias)

		var sent []gotgbot.Message
		var err error
		var retryErrors []error
		cachedBatch := isCachedMediaBatch(batch.Medias)
		repairedPhotos := false
		for attempt := 0; attempt <= maxSendRetries; attempt++ {
			sent, err = sendWithReusableMedia(b, ctx.EffectiveMessage, len(batch.Medias), attempt == 0 && !cachedBatch, len(allSent) == 0, batch.Medias,
				func() ([]gotgbot.InputMedia, bool) { return f.reuseBatch(batch.Medias, i) },
				func(media []gotgbot.InputMedia) ([]gotgbot.Message, error) {
					request := batch
					request.Medias = media
					return sendMediaBatch(b, ctx, request, url, i18n)
				})
			if err == nil {
				break
			}
			canRetry := len(allSent) == 0 && len(sent) == 0 && attempt < maxSendRetries
			if errors.Is(err, context.Canceled) {
				break
			}
			if retryAfter, isFlood := mediaFloodWait(err); isFlood {
				if retryAfter > 0 {
					handleFloodWait(ctx.EffectiveMessage.Chat.Id, retryAfter)
				}
				if retryAfter > 0 && canRetry && rewindMediaBatch(batch.Medias) {
					retryErrors = append(retryErrors, err)
					continue
				}
				break
			}
			if !canRetry {
				break
			}
			if isTransientNetworkError(err) {
				if !rewindMediaBatch(batch.Medias) {
					break
				}
				backoff := time.Duration(1<<attempt) * time.Second
				slog.Info("Transient network error, retrying",
					"postUrl", url, "error", err, "attempt", attempt+1, "backoff", backoff)
				if !sleepRetryOrShutdown(backoff) {
					err = errors.Join(err, lifecycle.ShutdownContext().Err())
					break
				}
				retryErrors = append(retryErrors, err)
				continue
			}
			if !repairedPhotos && repairRejectedPhotos(batch.Medias, err) {
				repairedPhotos = true
				if !rewindMediaBatch(batch.Medias) {
					break
				}
				slog.Info("Retrying with re-encoded photos", "postUrl", url, "error", err)
				retryErrors = append(retryErrors, err)
				continue
			}
			break
		}

		allSent = append(allSent, sent...)
		if err == nil && len(sent) != len(batch.Medias) {
			err = fmt.Errorf("expected %d messages, got %d", len(batch.Medias), len(sent))
		}
		if err != nil {
			if len(retryErrors) > 0 {
				err = errors.Join(append(retryErrors, err)...)
			}
			batchErrors = append(batchErrors, fmt.Errorf("media batch %d: %w", i/10+1, err))
			if errors.Is(err, context.Canceled) {
				break
			}
			if isChatUnavailableError(err) {
				blockChat(ctx.EffectiveMessage.Chat.Id, err.Error())
				break
			}
			if isIgnorableMediaSendError(err) {
				continue
			}
			slog.Error("Couldn't send media batch", "ChatID", ctx.EffectiveMessage.Chat.Id, "postUrl", url, "error", err.Error(), "batch", i/10+1)
		}
	}
	return allSent, errors.Join(batchErrors...)
}

func mediaFloodWait(err error) (int, bool) {
	seconds, limited := telegram.FloodWaitSeconds(err)
	if seconds > 0 {
		return int(seconds), true
	}
	if seconds, ok := telegram.ParseFloodWaitText(err); ok {
		return seconds, true
	}
	return 0, limited
}

func sleepRetryOrShutdown(d time.Duration) bool {
	ctx := lifecycle.ShutdownContext()
	if ctx.Err() != nil {
		return false
	}
	if ctx.Done() == nil {
		sleepFunc(d)
		return true
	}
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		if !timer.Stop() {
			<-timer.C
		}
		return false
	case <-timer.C:
		return true
	}
}
