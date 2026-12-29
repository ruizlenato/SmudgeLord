// Package medias handles downloading and sending media from supported platforms.
package medias

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	callbackquery "github.com/PaulSonOfLars/gotgbot/v2/ext/handlers/filters/callbackquery"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/bluesky"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/facebook"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/instagram"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/pinterest"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/reddit"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/substack"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/threads"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/tiktok"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/twitter"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/xiaohongshu"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/youtube"
	"github.com/ruizlenato/smudgelord/internal/modules/referral"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	regexMedia            = `https?://(?:[a-z]{2}\.)?(?:m|vm|vt|www|mobile)?(?:\.)?(?:(?:instagram|twitter|x|tiktok|reddit|bsky|threads|xiaohongshu|xhslink|rednote|substack|pinterest|facebook)\.(?:com|net|app)|youtube\.com/shorts|fb\.watch)/(?:\S*)`
	maxSizeCaption        = 1024
	chatActionUploadDoc   = "upload_document"
	chatActionUploadVoice = "upload_voice"
	chatActionUploadVideo = "upload_video"
)

var mediaRegex = regexp.MustCompile(regexMedia)

type MediaHandler struct {
	Name    string
	Pattern *regexp.Regexp
	Handler func(string, downloader.Options) downloader.PostInfo
}

var mediaHandlers = []MediaHandler{
	{Name: "BlueSky", Pattern: regexp.MustCompile(`bsky.app/`), Handler: bluesky.Handle},
	{Name: "Facebook", Pattern: regexp.MustCompile(`(facebook.com|fb.watch)/`), Handler: facebook.Handle},
	{Name: "Instagram", Pattern: regexp.MustCompile(`instagram.com/`), Handler: instagram.Handle},
	{Name: "Pinterest", Pattern: regexp.MustCompile(`pinterest.com/`), Handler: pinterest.Handle},
	{Name: "Reddit", Pattern: regexp.MustCompile(`reddit.com/`), Handler: reddit.Handle},
	{Name: "Substack", Pattern: regexp.MustCompile(`substack.com/`), Handler: substack.Handle},
	{Name: "Threads", Pattern: regexp.MustCompile(`threads.com/`), Handler: threads.Handle},
	{Name: "TikTok", Pattern: regexp.MustCompile(`tiktok.com/`), Handler: tiktok.Handle},
	{Name: "Twitter/X", Pattern: regexp.MustCompile(`(twitter|x).com/`), Handler: twitter.Handle},
	{Name: "XiaoHongShu", Pattern: regexp.MustCompile(`(xiaohongshu|xhslink|rednote)\.com/`), Handler: xiaohongshu.Handle},
	{Name: "YouTube", Pattern: regexp.MustCompile(`youtube.com/`), Handler: youtube.Handle},
}

func extractURL(text string) (string, bool) {
	match := mediaRegex.FindStringSubmatch(text)
	if len(match) < 1 {
		return "", false
	}
	return match[0], true
}

func processMedia(text string, opts downloader.Options) downloader.PostInfo {
	var postInfo downloader.PostInfo
	for _, handler := range mediaHandlers {
		if handler.Pattern.MatchString(text) {
			postInfo = handler.Handler(text, opts)
			postInfo.Service = handler.Name
			break
		}
	}
	return postInfo
}

func shouldProcessMedia(message *gotgbot.Message) bool {
	if message == nil {
		return false
	}

	if strings.HasPrefix(message.Text, "/dl") || message.Chat.Type == gotgbot.ChatTypePrivate {
		return true
	}

	return getMediasAuto(message.Chat.Id)
}

func noMediaMessage(ctx *ext.Context, postInfo downloader.PostInfo) string {
	i18n := localization.Get(ctx)
	if postInfo.Unavailable {
		switch strings.ToLower(strings.TrimSpace(postInfo.UnavailableReason)) {
		case "geoblocked":
			return i18n("media-unavailable-geoblocked")
		case "disk-space":
			return i18n("media-storage-full")
		case "age-restricted":
			return i18n("media-unavailable-age-restricted")
		}
		return i18n("media-unavailable")
	}
	return i18n("no-media-found")
}

func noMediaSupportKeyboard(i18n func(string, ...map[string]any) string) gotgbot.InlineKeyboardMarkup {
	return gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{
		Text: i18n("problem-report-button"),
		Url:  utils.SupportGroupURL,
	}}}}
}

func mediaDownloadHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil || !shouldProcessMedia(ctx.EffectiveMessage) {
		return nil
	}
	if !canPostInChat(b, &ctx.EffectiveMessage.Chat) {
		return nil
	}
	i18n := localization.Get(ctx)
	url, found := extractURL(ctx.EffectiveMessage.Text)
	if !found {
		sendMessageWithEphemeralFallback(b, ctx.EffectiveMessage.Chat.Id, i18n("no-link-provided"), &gotgbot.SendMessageOpts{
			ParseMode:                  gotgbot.ParseModeHTML,
			ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
			EphemeralMessageParameters: ephemeralParams(ctx),
		})
		return nil
	}

	downloadAndSend(b, ctx, url, i18n)
	return nil
}

func downloadAndSend(b *gotgbot.Bot, ctx *ext.Context, url string, i18n func(string, ...map[string]any) string) bool {
	postInfo, flight, release, err := acquireSharedDelivery(downloader.ShutdownContext(), url, func() downloader.PostInfo {
		return processMedia(url, downloader.Options{BotPremium: b.User.IsPremium})
	})
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("Couldn't prepare shared media", "error", err)
		}
		return false
	}
	defer release()

	if len(postInfo.Medias) == 0 && postInfo.Article == nil {
		handleNoMediaNotice(b, ctx, postInfo, i18n)
		return false
	}

	if len(postInfo.Medias) > 0 && !prepareCaption(&postInfo, url, i18n) {
		return false
	}

	return flight.sendMedia(b, ctx, postInfo, url, i18n)
}

func ephemeralParams(ctx *ext.Context) *gotgbot.EphemeralMessageParameters {
	if !utils.IsGroupLikeChat(ctx.EffectiveMessage.Chat.Type) || ctx.EffectiveMessage.From == nil {
		return nil
	}
	return &gotgbot.EphemeralMessageParameters{ReceiverUserId: ctx.EffectiveMessage.From.Id}
}

func sendMessageWithEphemeralFallback(b *gotgbot.Bot, chatID int64, text string, opts *gotgbot.SendMessageOpts) {
	if _, err := b.SendMessageWithContext(context.Background(), chatID, text, opts); err != nil && opts.EphemeralMessageParameters != nil {
		slog.Warn("Couldn't send ephemeral message, falling back to a regular one", "ChatID", chatID, "Error", err.Error())
		opts.EphemeralMessageParameters = nil
		_, _ = b.SendMessageWithContext(context.Background(), chatID, text, opts)
	}
}

func sendRichMessageWithEphemeralFallback(b *gotgbot.Bot, chatID int64, richMessage gotgbot.InputRichMessage, opts *gotgbot.SendRichMessageOpts) {
	if _, err := b.SendRichMessageWithContext(context.Background(), chatID, richMessage, opts); err != nil && opts.EphemeralMessageParameters != nil {
		slog.Warn("Couldn't send ephemeral message, falling back to a regular one", "ChatID", chatID, "Error", err.Error())
		opts.EphemeralMessageParameters = nil
		_, _ = b.SendRichMessageWithContext(context.Background(), chatID, richMessage, opts)
	}
}

func handleNoMediaNotice(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, i18n func(string, ...map[string]any) string) {
	chatID := ctx.EffectiveMessage.Chat.Id
	chatType := ctx.EffectiveMessage.Chat.Type

	if postInfo.NoMedia {
		if postInfo.FileTooLarge {
			var text string
			if postInfo.FileTooLargeSize > 0 {
				text = i18n("video-too-large-with-size", map[string]any{"size": utils.FormatBytes(postInfo.FileTooLargeSize)})
			} else {
				text = i18n("video-too-large")
			}
			html := utils.RichHTML(text)

			var requestedUserID int64
			if ctx.EffectiveMessage.From != nil {
				requestedUserID = ctx.EffectiveMessage.From.Id
			}
			canOfferButtons := postInfo.ID != "" && requestedUserID != 0

			bigSectionShown := false
			if canOfferButtons && postInfo.FileTooLargeSize > 0 && postInfo.FileTooLargeSize <= downloader.MaxBigVideoSize {
				status := referral.GetBigVideoStatus(requestedUserID)
				switch {
				case status.CanDownload():
					html += "\n<hr/>\n" + utils.RichHTML(i18n("video-too-large-full-quality", map[string]any{
						"size":         utils.FormatBytes(postInfo.FileTooLargeSize),
						"daily":        status.DailyRemaining,
						"daily-quota":  referral.BigVideoDailyQuota,
						"weekly":       status.WeeklyRemaining,
						"weekly-quota": referral.BigVideoWeeklyQuota,
					}))
					callbackData := fmt.Sprintf("_bvid|%s|%d|%d", postInfo.ID, ctx.EffectiveMessage.MessageId, requestedUserID)
					html += "\n" + utils.RichMessageButtonRow(utils.RichMessageButton(i18n("full-quality-download-button",
						map[string]any{"size": utils.FormatBytes(postInfo.FileTooLargeSize)}), "primary", "callback_data", "data", callbackData))
				case status.Unlocked():
					html += "\n<hr/>\n" + utils.RichHTML(i18n("video-too-large-full-quota", map[string]any{
						"daily-quota":  referral.BigVideoDailyQuota,
						"weekly-quota": referral.BigVideoWeeklyQuota,
					}))
				default:
					html += "\n<hr/>\n" + utils.RichHTML(i18n("video-too-large-full-locked",
						map[string]any{"required": referral.RequiredReferrals}))
					html += "\n" + utils.RichMessageButtonRow(utils.RichMessageButton(i18n("referral-unlock-button", map[string]any{
						"count":    status.Referrals,
						"required": referral.RequiredReferrals,
					}), "primary", "callback_data", "data", "_refpnl"))
				}
				html += "\n" + utils.RichMessageButtonRow(utils.RichMessageButton(i18n("donation-button"), "success", "url", "url", fmt.Sprintf("https://t.me/%s?start=donate", b.User.Username)))
				bigSectionShown = true
			}

			if postInfo.FileTooLargeAlternativeSize > 0 {
				html += "\n<hr/>\n" + utils.RichHTML(i18n("video-too-large-alternative",
					map[string]any{"size": utils.FormatBytes(postInfo.FileTooLargeAlternativeSize)}))
				if canOfferButtons {
					callbackData := fmt.Sprintf("_qvid|%s|%d|%d", postInfo.ID, ctx.EffectiveMessage.MessageId, requestedUserID)
					html += "\n" + utils.RichMessageButtonRow(utils.RichMessageButton(i18n("download-small-variant-button"), "primary", "callback_data", "data", callbackData))
				}
			}

			if !bigSectionShown {
				html += "\n" + utils.RichMessageButtonRow(utils.RichMessageButton(i18n("donation-button"), "success", "url", "url", fmt.Sprintf("https://t.me/%s?start=donate", b.User.Username)))
			}

			sendRichMessageWithEphemeralFallback(b, chatID, gotgbot.InputRichMessage{Html: html}, &gotgbot.SendRichMessageOpts{
				ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
				EphemeralMessageParameters: ephemeralParams(ctx),
			})
			return
		}
		if postInfo.Unavailable {
			if utils.IsGroupLikeChat(chatType) && postInfo.UnavailableReason == "" && !getMediasErrors(chatID) {
				return
			}
			sendNoMediaNotice(b, ctx, postInfo, i18n)
		}
		return
	}

	if utils.IsGroupLikeChat(chatType) && !getMediasErrors(chatID) {
		return
	}
	sendNoMediaNotice(b, ctx, postInfo, i18n)
}

func sendNoMediaNotice(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, i18n func(string, ...map[string]any) string) {
	opts := &gotgbot.SendMessageOpts{
		ParseMode:                  gotgbot.ParseModeHTML,
		ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		EphemeralMessageParameters: ephemeralParams(ctx),
	}
	if !isAgeRestricted(postInfo) {
		opts.ReplyMarkup = noMediaSupportKeyboard(i18n)
	}
	sendMessageWithEphemeralFallback(b, ctx.EffectiveMessage.Chat.Id, noMediaMessage(ctx, postInfo), opts)
}

func isAgeRestricted(postInfo downloader.PostInfo) bool {
	return postInfo.Unavailable && strings.EqualFold(strings.TrimSpace(postInfo.UnavailableReason), "age-restricted")
}

func mediasInlineQuery(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.InlineQuery == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	var results []gotgbot.InlineQueryResult
	query := ctx.InlineQuery.Query
	if mediaRegex.MatchString(query) {
		results = []gotgbot.InlineQueryResult{gotgbot.InlineQueryResultArticle{
			Id:          "media",
			Title:       i18n("click-to-download-media"),
			Description: "Link: " + query,
			InputMessageContent: gotgbot.InputTextMessageContent{
				MessageText: "Baixando...",
				ParseMode:   gotgbot.ParseModeHTML,
			},
			ReplyMarkup: &gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{Text: "⏳", CallbackData: "NONE"}}}},
		}}
	} else {
		results = []gotgbot.InlineQueryResult{gotgbot.InlineQueryResultArticle{
			Id:          "unsupported-link",
			Title:       i18n("unsupported-link-title"),
			Description: i18n("unsupported-link-description"),
			InputMessageContent: gotgbot.InputTextMessageContent{
				MessageText: i18n("unsupported-link"),
				ParseMode:   gotgbot.ParseModeHTML,
			},
			ReplyMarkup: &gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{Text: "❌", CallbackData: "NONE"}}}},
		}}
	}
	cacheTime := int64(0)
	_, _ = b.AnswerInlineQueryWithContext(context.Background(), ctx.InlineQuery.Id, results, &gotgbot.AnswerInlineQueryOpts{CacheTime: &cacheTime})
	return nil
}

func MediasInline(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.ChosenInlineResult == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	inlineResult := ctx.ChosenInlineResult
	postInfo := processMedia(inlineResult.Query, downloader.Options{BotPremium: b.User.IsPremium})
	defer func() {
		if postInfo.Cleanup != nil {
			postInfo.Cleanup()
		}
	}()
	if len(postInfo.Medias) == 0 {
		if postInfo.NoMedia {
			return nil
		}
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
			Text:            noMediaMessage(ctx, postInfo),
			InlineMessageId: inlineResult.InlineMessageId,
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyMarkup:     noMediaSupportKeyboard(i18n),
		})
		return nil
	}
	captionMultiple := ""
	if len(postInfo.Medias) > 1 {
		captionMultiple = "\n\n" + i18n("media-multiple-items", map[string]any{"count": len(postInfo.Medias)})
	}
	postInfo.Caption = utils.SanitizeTelegramHTML(postInfo.Caption)
	available := maxSizeCaption - utf8.RuneCountInString(captionMultiple)
	if utf8.RuneCountInString(postInfo.Caption) > available {
		if truncate := available - 3; truncate > 0 {
			postInfo.Caption = string([]rune(postInfo.Caption)[:truncate]) + "..."
		}
	}
	postInfo.Caption += captionMultiple

	uploaded, err := uploadMediaToLogChannel(context.Background(), b, postInfo.Medias[0], postInfo.InvertMedia)
	if err != nil {
		errorID := utils.NewUserErrorID(inlineResult.From.Id)
		utils.LogErrorWithID("Failed to upload media to log channel", errorID, err, "query", inlineResult.Query)
		sendInlineError(ctx, b, inlineResult.InlineMessageId, i18n, errorID)
		return nil
	}
	_, _ = b.DeleteMessageWithContext(context.Background(), uploaded.Chat.Id, uploaded.MessageId, nil)
	var media gotgbot.InputMedia
	buttonText := i18n("open-link", map[string]any{"service": postInfo.Service})
	if uploaded.Photo != nil {
		media = &gotgbot.InputMediaPhoto{
			Media:                 gotgbot.InputFileByID(uploaded.Photo[0].FileId),
			Caption:               postInfo.Caption,
			ParseMode:             gotgbot.ParseModeHTML,
			ShowCaptionAboveMedia: postInfo.InvertMedia,
		}
	} else if uploaded.Video != nil {
		media = &gotgbot.InputMediaVideo{
			Media:                 gotgbot.InputFileByID(uploaded.Video.FileId),
			Caption:               postInfo.Caption,
			ParseMode:             gotgbot.ParseModeHTML,
			ShowCaptionAboveMedia: postInfo.InvertMedia,
			SupportsStreaming:     true,
		}
	}
	if media == nil {
		errorID := utils.NewUserErrorID(inlineResult.From.Id)
		utils.LogErrorWithID("Unable to determine inline media type", errorID, nil, "query", inlineResult.Query)
		sendInlineError(ctx, b, inlineResult.InlineMessageId, i18n, errorID)
		return nil
	}
	_, _, err = b.EditMessageMediaWithContext(context.Background(), media, &gotgbot.EditMessageMediaOpts{
		InlineMessageId: inlineResult.InlineMessageId,
		ReplyMarkup:     openLinkKeyboard(buttonText, inlineResult.Query),
	})
	if err != nil {
		errorID := utils.NewUserErrorID(inlineResult.From.Id)
		utils.LogErrorWithID("Failed to edit inline message media", errorID, err, "query", inlineResult.Query)
		sendInlineError(ctx, b, inlineResult.InlineMessageId, i18n, errorID)
	}
	return nil
}

func uploadMediaToLogChannel(ctx context.Context, b *gotgbot.Bot, media gotgbot.InputMedia, invert bool) (*gotgbot.Message, error) {
	normalizeMediaPhoto(media, false)
	rewindMedia(media)
	waitForMediaSendSlot(config.LogChannelID, true, 1)
	waitForGlobalSlot()
	switch v := media.(type) {
	case *gotgbot.InputMediaPhoto:
		return b.SendPhotoWithContext(ctx, config.LogChannelID, v.Media, &gotgbot.SendPhotoOpts{ShowCaptionAboveMedia: invert})
	case *gotgbot.InputMediaVideo:
		return b.SendVideoWithContext(ctx, config.LogChannelID, v.Media, &gotgbot.SendVideoOpts{
			SupportsStreaming:     v.SupportsStreaming,
			Thumbnail:             v.Thumbnail,
			ShowCaptionAboveMedia: invert,
		})
	default:
		return nil, fmt.Errorf("unsupported media type: %T", media)
	}
}

func sendInlineError(ctx *ext.Context, b *gotgbot.Bot, inlineID string, i18n func(string, ...map[string]any) string, errorID string) {
	_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
		Text:            utils.BuildErrorReportMessage(i18n, "media-error-summary", errorID),
		InlineMessageId: inlineID,
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyMarkup:     utils.ErrorReportKeyboard(i18n),
	})
}

func youtubeDownloadHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil {
		return nil
	}
	if !canPostInChat(b, &ctx.EffectiveMessage.Chat) {
		return nil
	}
	i18n := localization.Get(ctx)
	var videoURL string
	if ctx.EffectiveMessage.ReplyToMessage != nil && ctx.EffectiveMessage.ReplyToMessage.Text != "" {
		videoURL = ctx.EffectiveMessage.ReplyToMessage.Text
	} else if fields := strings.Fields(ctx.EffectiveMessage.Text); len(fields) > 1 {
		videoURL = fields[1]
	} else {
		sendMessageWithEphemeralFallback(b, ctx.EffectiveMessage.Chat.Id, i18n("youtube-no-url"), &gotgbot.SendMessageOpts{
			ParseMode:                  gotgbot.ParseModeHTML,
			ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
			EphemeralMessageParameters: ephemeralParams(ctx),
		})
		return nil
	}
	video, _, err := youtube.GetVideo(videoURL)
	if err != nil || video == nil || video.Formats == nil {
		msgKey := "youtube-invalid-url"
		if youtube.IsAgeRestrictedError(err) {
			msgKey = "media-unavailable-age-restricted"
		} else if youtube.IsGeoBlockedError(err) {
			msgKey = "media-unavailable-geoblocked"
		} else if youtube.IsUnavailableError(err) {
			msgKey = "media-unavailable"
		}
		sendMessageWithEphemeralFallback(b, ctx.EffectiveMessage.Chat.Id, i18n(msgKey), &gotgbot.SendMessageOpts{
			ParseMode:                  gotgbot.ParseModeHTML,
			ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
			EphemeralMessageParameters: ephemeralParams(ctx),
		})
		return nil
	}
	videoStream := youtube.GetBestQualityVideoStream(video.Formats.Type("video/mp4"))
	audioStream, audioErr := youtube.GetAudioFormat(video)
	if videoStream.ItagNo == 0 || audioErr != nil {
		sendMessageWithEphemeralFallback(b, ctx.EffectiveMessage.Chat.Id, i18n("youtube-invalid-url"), &gotgbot.SendMessageOpts{
			ParseMode:                  gotgbot.ParseModeHTML,
			ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
			EphemeralMessageParameters: ephemeralParams(ctx),
		})
		return nil
	}
	text := i18n("youtube-video-info", map[string]any{
		"title":     video.Title,
		"author":    video.Author,
		"audioSize": fmt.Sprintf("%.2f", float64(audioStream.ContentLength)/(1024*1024)),
		"videoSize": fmt.Sprintf("%.2f", float64(videoStream.ContentLength+audioStream.ContentLength)/(1024*1024)),
		"duration":  video.Duration.String(),
	})
	keyboard := &gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{
		{Text: i18n("youtube-download-audio-button"), CallbackData: fmt.Sprintf("_aud|%s|%d|%d|%d|%d", video.ID, audioStream.ItagNo, audioStream.ContentLength, ctx.EffectiveMessage.MessageId, ctx.EffectiveMessage.From.Id)},
		{Text: i18n("youtube-download-video-button"), CallbackData: fmt.Sprintf("_vid|%s|%d|%d|%d|%d", video.ID, videoStream.ItagNo, videoStream.ContentLength+audioStream.ContentLength, ctx.EffectiveMessage.MessageId, ctx.EffectiveMessage.From.Id)},
	}}}
	_, _ = b.SendMessageWithContext(context.Background(), ctx.EffectiveMessage.Chat.Id, text, &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		ReplyMarkup:     keyboard,
	})
	return nil
}

func youtubeDownloadCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	i18n := localization.Get(ctx)
	if !canPostInChat(b, &chat) {
		answerChatUnavailable(b, ctx, i18n)
		return nil
	}
	messageID := ctx.CallbackQuery.Message.GetMessageId()
	data := strings.Split(ctx.CallbackQuery.Data, "|")
	if len(data) < 6 {
		errorID := utils.NewUserErrorID(ctx.CallbackQuery.From.Id)
		utils.LogErrorWithID("Invalid youtube callback data", errorID, fmt.Errorf("invalid callback payload"), "data", ctx.CallbackQuery.Data)
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: utils.BuildErrorReportAlert(i18n, "youtube-error-summary", errorID), ShowAlert: true})
		return nil
	}
	requestedUser, _ := strconv.Atoi(data[5])
	if ctx.CallbackQuery.From.Id != int64(requestedUser) {
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("denied-button-alert"), ShowAlert: true})
		return nil
	}
	replyToMessageID, err := strconv.ParseInt(data[4], 10, 64)
	if err != nil || replyToMessageID <= 0 {
		replyToMessageID = messageID
	}
	size, _ := strconv.ParseInt(data[3], 10, 64)
	sizeLimit := int64(1572864000)
	if config.BotAPIURL == "" {
		sizeLimit = 52428800
	}
	if size > sizeLimit {
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("video-exceeds-limit", map[string]any{"size": sizeLimit}), ShowAlert: true})
		return nil
	}
	_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: i18n("downloading"), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML})
	format := "audio"
	if data[0] == "_vid" {
		format = "video"
	}
	cacheFound, cacheErr := trySendCachedYoutubeMedia(ctx, b, data, format, replyToMessageID)
	if cacheFound && cacheErr == nil {
		_, _ = b.DeleteMessageWithContext(context.Background(), chat.Id, messageID, nil)
		if replyToMessageID != messageID {
			deleteLinkMessageIfEnabled(b, chat, replyToMessageID)
		}
		return nil
	}
	mediaFile, cleanup, video, err := youtube.Downloader(data)
	if err != nil {
		errorID := utils.NewUserErrorID(ctx.CallbackQuery.From.Id)
		utils.LogErrorWithID("Failed to download youtube media", errorID, err, "videoID", data[1])
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: utils.BuildErrorReportMessage(i18n, "youtube-error-summary", errorID), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML, ReplyMarkup: utils.ErrorReportKeyboard(i18n)})
		return nil
	}
	if cleanup != nil {
		defer cleanup()
	}
	itag, _ := strconv.Atoi(data[2])
	_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: i18n("uploading"), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML})
	action := chatActionUploadVoice
	if data[0] == "_vid" {
		action = chatActionUploadVideo
	}
	_, _ = b.SendChatActionWithContext(context.Background(), chat.Id, action, nil)
	thumbnailBytes, _ := downloader.FetchBytesFromURL(youtube.ThumbnailURL(video))
	caption := fmt.Sprintf("<b>%s:</b> %s", video.Author, video.Title)
	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-%s_%s", video.Author, video.Title))
	var sent *gotgbot.Message
	switch data[0] {
	case "_aud":
		waitForMediaSendSlot(chat.Id, utils.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		sent, err = b.SendAudioWithContext(context.Background(), chat.Id, gotgbot.InputFileByReader(filename, mediaFile), &gotgbot.SendAudioOpts{
			Caption:         caption,
			ParseMode:       gotgbot.ParseModeHTML,
			Performer:       video.Author,
			Title:           video.Title,
			Thumbnail:       gotgbot.InputFileByReader(filename, bytes.NewReader(thumbnailBytes)),
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: replyToMessageID},
		})
	case "_vid":
		waitForMediaSendSlot(chat.Id, utils.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		sent, err = b.SendVideoWithContext(context.Background(), chat.Id, gotgbot.InputFileByReader(filename, mediaFile), &gotgbot.SendVideoOpts{
			Caption:           caption,
			ParseMode:         gotgbot.ParseModeHTML,
			SupportsStreaming: true,
			Width:             int64(video.Formats.Itag(itag)[0].Width),
			Height:            int64(video.Formats.Itag(itag)[0].Height),
			Thumbnail:         gotgbot.InputFileByReader(filename, bytes.NewReader(thumbnailBytes)),
			ReplyParameters:   &gotgbot.ReplyParameters{MessageId: replyToMessageID},
		})
	}
	if err != nil {
		errorID := utils.NewUserErrorID(ctx.CallbackQuery.From.Id)
		utils.LogErrorWithID("Couldn't send youtube media", errorID, err, "format", data[0], "videoID", data[1])
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: utils.BuildErrorReportMessage(i18n, "youtube-error-summary", errorID), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML, ReplyMarkup: utils.ErrorReportKeyboard(i18n)})
		return nil
	}
	_, _ = b.DeleteMessageWithContext(context.Background(), chat.Id, messageID, nil)
	if replyToMessageID != messageID {
		deleteLinkMessageIfEnabled(b, chat, replyToMessageID)
	}
	if cacheErr := downloader.SetYoutubeCache(sent, data[1]); cacheErr != nil {
		slog.Error("Couldn't set youtube cache", "error", cacheErr)
	}
	return nil
}

func variantDownloadCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	callbackChat := ctx.CallbackQuery.Message.GetChat()
	i18n := localization.Get(ctx)
	if !canPostInChat(b, &callbackChat) {
		answerChatUnavailable(b, ctx, i18n)
		return nil
	}
	big := strings.HasPrefix(ctx.CallbackQuery.Data, "_bvid")
	failedKey := "video-too-large-no-alternative"
	if big {
		failedKey = "video-too-large-full-failed"
	}

	data := strings.Split(ctx.CallbackQuery.Data, "|")
	if len(data) != 4 {
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
			Text: utils.StripTags(i18n(failedKey)), ShowAlert: true,
		})
		return nil
	}
	requestedUser, _ := strconv.Atoi(data[3])
	if requestedUser == 0 || ctx.CallbackQuery.From.Id != int64(requestedUser) {
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
			Text: i18n("denied-button-alert"), ShowAlert: true,
		})
		return nil
	}
	var reservationID int64
	if big {
		id, ok, err := referral.ReserveBigVideoDownload(int64(requestedUser))
		if err != nil {
			slog.Error("Couldn't reserve big video download", "UserID", requestedUser, "Error", err.Error())
			_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
				Text: utils.StripTags(i18n(failedKey)), ShowAlert: true,
			})
			return nil
		}
		if !ok {
			if !referral.IsUnlocked(int64(requestedUser)) {
				_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
					Text: utils.StripTags(i18n("video-too-large-full-locked", map[string]any{"required": referral.RequiredReferrals})), ShowAlert: true,
				})
			} else {
				_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
					Text: utils.StripTags(i18n("video-too-large-full-quota", map[string]any{
						"daily-quota":  referral.BigVideoDailyQuota,
						"weekly-quota": referral.BigVideoWeeklyQuota,
					})), ShowAlert: true,
				})
			}
			return nil
		}
		reservationID = id
	}
	var success bool
	defer func() {
		if reservationID != 0 && !success {
			referral.ReleaseBigVideoDownload(reservationID)
		}
	}()

	chat := ctx.CallbackQuery.Message.GetChat()
	noticeMessageID := ctx.CallbackQuery.Message.GetMessageId()
	replyToMessageID, _ := strconv.ParseInt(data[2], 10, 64)
	if replyToMessageID <= 0 {
		replyToMessageID = noticeMessageID
	}

	_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, nil)
	_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
		RichMessage: &gotgbot.InputRichMessage{Html: utils.RichHTML(i18n("downloading"))},
		ChatId:      chat.Id,
		MessageId:   noticeMessageID,
	})

	postURL := fmt.Sprintf("https://x.com/i/web/status/%s", data[1])
	postInfo := processMedia(postURL, downloader.Options{
		BotPremium:       b.User.IsPremium,
		ForceSmallVideos: !big,
		ForceBigVideos:   big,
	})
	defer func() {
		if postInfo.Cleanup != nil {
			postInfo.Cleanup()
		}
	}()

	if len(postInfo.Medias) == 0 {
		slog.Warn("variantDownloadCallback: no media downloaded",
			"postURL", postURL, "big", big, "FileTooLarge", postInfo.FileTooLarge)
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
			RichMessage: &gotgbot.InputRichMessage{Html: utils.RichHTML(i18n(failedKey))},
			ChatId:      chat.Id,
			MessageId:   noticeMessageID,
		})
		return nil
	}

	if !prepareCaption(&postInfo, postURL, i18n) {
		return nil
	}

	ctx.EffectiveMessage = &gotgbot.Message{
		MessageId: replyToMessageID,
		Chat:      chat,
		From:      &gotgbot.User{Id: ctx.CallbackQuery.From.Id},
	}
	if (*downloadFlight)(nil).sendMedia(b, ctx, postInfo, postURL, i18n) {
		success = true
		_, _ = b.DeleteMessageWithContext(context.Background(), chat.Id, noticeMessageID, nil)
	} else {
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
			RichMessage: &gotgbot.InputRichMessage{Html: utils.RichHTML(i18n(failedKey))},
			ChatId:      chat.Id,
			MessageId:   noticeMessageID,
		})
	}
	return nil
}

func trySendCachedYoutubeMedia(ctx *ext.Context, b *gotgbot.Bot, data []string, format string, replyToMessageID int64) (bool, error) {
	fileID, caption, err := downloader.GetYoutubeCache(data[1], format)
	if err != nil {
		return false, err
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	reply := &gotgbot.ReplyParameters{MessageId: replyToMessageID}
	switch data[0] {
	case "_aud":
		waitForMediaSendSlot(chat.Id, utils.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		_, err = b.SendAudioWithContext(context.Background(), chat.Id, gotgbot.InputFileByID(fileID), &gotgbot.SendAudioOpts{Caption: caption, ParseMode: gotgbot.ParseModeHTML, ReplyParameters: reply})
	case "_vid":
		waitForMediaSendSlot(chat.Id, utils.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		_, err = b.SendVideoWithContext(context.Background(), chat.Id, gotgbot.InputFileByID(fileID), &gotgbot.SendVideoOpts{Caption: caption, ParseMode: gotgbot.ParseModeHTML, ReplyParameters: reply})
	}
	return err == nil, err
}

func Load(dispatcher *ext.Dispatcher) {
	dispatcher.AddHandler(handlers.NewInlineQuery(func(iq *gotgbot.InlineQuery) bool {
		return mediaRegex.MatchString(iq.Query)
	}, mediasInlineQuery))
	dispatcher.AddHandler(handlers.NewMessage(func(m *gotgbot.Message) bool {
		return m != nil && mediaRegex.MatchString(m.Text)
	}, mediaDownloadHandler))
	dispatcher.AddHandler(utils.NewDisableableCommand("ytdl", youtubeDownloadHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_vid"), youtubeDownloadCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_aud"), youtubeDownloadCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_qvid"), variantDownloadCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_bvid"), variantDownloadCallback))
	dispatcher.AddHandler(handlers.NewMyChatMember(nil, myChatMemberHandler))

	utils.SaveHelp("medias")
}
