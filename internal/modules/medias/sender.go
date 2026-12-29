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
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

func isIgnorableMediaSendError(err error) bool {
	if err == nil {
		return false
	}
	errMsg := strings.ToLower(err.Error())
	ignorableErrors := []string{
		"not enough rights to send videos to the chat",
		"not enough rights to send photos to the chat",
		"message to be replied not found",
		"topic_closed",
		"topic_deleted",
	}

	for _, expected := range ignorableErrors {
		if strings.Contains(errMsg, expected) {
			return true
		}
	}

	return false
}

func isTransientNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	errMsg := strings.ToLower(err.Error())
	transientPatterns := []string{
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
	}
	for _, pattern := range transientPatterns {
		if strings.Contains(errMsg, pattern) {
			return true
		}
	}
	return false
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
		return nil, fmt.Errorf("unsupported media type: %T", media)
	}
}

func sendWithReusableMedia[T any](
	b *gotgbot.Bot,
	msg *gotgbot.Message,
	cost int,
	showChatAction bool,
	original T,
	reuse func() (T, bool),
	send func(T) ([]gotgbot.Message, error),
) ([]gotgbot.Message, error) {
	wait := func() {
		waitForMediaSendSlot(msg.Chat.Id, utils.IsGroupLikeChat(msg.Chat.Type), cost)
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
		if len(sent) > 0 || !isRejectedFileID(err) {
			return sent, err
		}
		wait()
		if showChatAction {
			chatAction()
		}
	}
	return send(original)
}

func isRejectedFileID(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "wrong file identifier") ||
		strings.Contains(message, "wrong remote file identifier") ||
		strings.Contains(message, "invalid file id") ||
		strings.Contains(message, "file_id_invalid") ||
		strings.Contains(message, "file_reference_expired") ||
		strings.Contains(message, "file reference expired")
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
		if err != nil {
			return nil, err
		}
		if wrote == nil {
			return nil, errors.New("missing sent media message")
		}
		return []gotgbot.Message{*wrote}, nil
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
		return nil, fmt.Errorf("missing effective message")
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

	return sendWithReusableMedia(b, ctx.EffectiveMessage, 1, !isCachedRichMedia(mediaList), mediaList,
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
	if messageID <= 0 || !utils.IsGroupLikeChat(chat.Type) || !getMediasDeleteLink(chat.Id) {
		return
	}
	if _, err := b.DeleteMessageWithContext(context.Background(), chat.Id, messageID, nil); err != nil {
		slog.Debug("Couldn't delete link message", "ChatID", chat.Id, "MessageID", messageID, "Error", err.Error())
	}
}

func (f *downloadFlight) sendMedia(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, url string, i18n func(string, ...map[string]any) string) bool {
	msg := ctx.EffectiveMessage
	if msg == nil {
		return false
	}
	delivery := postInfo
	var sent []gotgbot.Message
	expected := len(postInfo.Medias)
	sentAsArticle := false
	if msg.Chat.Type != gotgbot.ChatTypePrivate && !getMediasCaption(msg.Chat.Id) {
		text := i18n("open-link", map[string]any{"service": postInfo.Service})
		delivery.Caption = fmt.Sprintf("<a href='%s'>🔗 %s</a>", html.EscapeString(url), html.EscapeString(text))
	} else if postInfo.Article != nil {
		article, err := f.sendAsArticle(b, ctx, delivery, url, i18n)
		if err != nil {
			slog.Warn("Couldn't send media as article, falling back to traditional send", "postUrl", url, "error", err)
		} else {
			sent = article
			expected = 1
			sentAsArticle = true
		}
	}

	if sent == nil {
		sent = f.sendMediaBatches(b, ctx, delivery, url, i18n)
	}
	complete := !postInfo.Incomplete && expected > 0 && len(sent) == expected
	if complete {
		cacheable := f.publishDelivery(postInfo, sent, sentAsArticle)
		deleteLinkMessageIfEnabled(b, msg.Chat, msg.MessageId)
		if cacheable {
			if err := downloader.SetMediaCache(sent, postInfo); err != nil && !errors.Is(err, downloader.ErrNoCacheableMedia) {
				slog.Error("Couldn't set media cache", "error", err)
			}
		}
	}
	return complete
}

func (f *downloadFlight) sendMediaBatches(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, url string, i18n func(string, ...map[string]any) string) []gotgbot.Message {
	if ctx.EffectiveMessage == nil {
		return nil
	}
	const maxSendRetries = 3
	var allSent []gotgbot.Message
	for i := 0; i < len(postInfo.Medias); i += 10 {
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
		cachedBatch := isCachedMediaBatch(batch.Medias)
		repairedPhotos := false
		for attempt := 0; attempt <= maxSendRetries; attempt++ {
			sent, err = sendWithReusableMedia(b, ctx.EffectiveMessage, len(batch.Medias), attempt == 0 && !cachedBatch, batch.Medias,
				func() ([]gotgbot.InputMedia, bool) { return f.reuseBatch(batch.Medias, i) },
				func(media []gotgbot.InputMedia) ([]gotgbot.Message, error) {
					request := batch
					request.Medias = media
					return sendMediaBatch(b, ctx, request, url, i18n)
				})
			if err == nil {
				break
			}
			if len(sent) > 0 {
				break
			}
			if retryAfter, isFlood := parseFloodWaitError(err); isFlood {
				handleFloodWait(ctx.EffectiveMessage.Chat.Id, retryAfter)
				if attempt < maxSendRetries && rewindMediaBatch(batch.Medias) {
					continue
				}
				break
			}
			if isTransientNetworkError(err) && attempt < maxSendRetries {
				if !rewindMediaBatch(batch.Medias) {
					break
				}
				backoff := time.Duration(1<<attempt) * time.Second
				slog.Info("Transient network error, retrying",
					"postUrl", url, "error", err, "attempt", attempt+1, "backoff", backoff)
				if !sleepRetryOrShutdown(backoff) {
					break
				}
				continue
			}
			if !repairedPhotos && attempt < maxSendRetries && repairRejectedPhotos(batch.Medias, err) {
				repairedPhotos = true
				if !rewindMediaBatch(batch.Medias) {
					break
				}
				slog.Info("Retrying with re-encoded photos", "postUrl", url, "error", err)
				continue
			}
			break
		}

		if err != nil {
			if isChatUnavailableError(err) {
				blockChat(ctx.EffectiveMessage.Chat.Id, err.Error())
				return allSent
			}
			if isIgnorableMediaSendError(err) {
				continue
			}
			slog.Error("Couldn't send media batch", "ChatID", ctx.EffectiveMessage.Chat.Id, "postUrl", url, "error", err.Error(), "batch", i/10+1)
			continue
		}
		if len(sent) != len(batch.Medias) {
			slog.Warn("Unexpected sent media count", "ChatID", ctx.EffectiveMessage.Chat.Id, "postUrl", url, "batch", i/10+1, "expected", len(batch.Medias), "sent", len(sent))
			continue
		}
		allSent = append(allSent, sent...)
	}
	return allSent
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
