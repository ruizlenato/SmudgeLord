package medias

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/youtube"
	"github.com/ruizlenato/smudgelord/internal/modules/referral"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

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
		_ = telegram.SendEphemeralText(context.Background(), b, telegram.EphemeralTargetForMessage(ctx.EffectiveMessage), telegram.PublicFallbackForNonPersonalContent, i18n("youtube-no-url"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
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
		_ = telegram.SendEphemeralText(context.Background(), b, telegram.EphemeralTargetForMessage(ctx.EffectiveMessage), telegram.PublicFallbackForNonPersonalContent, i18n(msgKey), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		})
		return nil
	}
	videoStream := youtube.GetBestQualityVideoStream(video.Formats.Type("video/mp4"))
	audioStream, audioErr := youtube.GetAudioFormat(video)
	if videoStream.ItagNo == 0 || audioErr != nil {
		_ = telegram.SendEphemeralText(context.Background(), b, telegram.EphemeralTargetForMessage(ctx.EffectiveMessage), telegram.PublicFallbackForNonPersonalContent, i18n("youtube-invalid-url"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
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
		errorID := telegram.NewUserErrorID(ctx.CallbackQuery.From.Id)
		telegram.LogErrorWithID("Invalid youtube callback data", errorID, fmt.Errorf("invalid callback payload"), "data", ctx.CallbackQuery.Data)
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: telegram.BuildErrorReportAlert(i18n, "youtube-error-summary", errorID), ShowAlert: true})
		return nil
	}
	requestedUser, _ := strconv.Atoi(data[5])
	if !telegram.IsCallbackOwner(ctx.CallbackQuery, int64(requestedUser)) {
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
	itag, _ := strconv.Atoi(data[2])
	cacheFound, cacheErr := trySendCachedYoutubeMedia(ctx, b, data[1], format, itag, replyToMessageID)
	if cacheFound && cacheErr == nil {
		_, _ = b.DeleteMessageWithContext(context.Background(), chat.Id, messageID, nil)
		if replyToMessageID != messageID {
			deleteLinkMessageIfEnabled(b, chat, replyToMessageID)
		}
		return nil
	}
	mediaFile, cleanup, video, err := youtube.Downloader(data)
	if err != nil {
		errorID := telegram.NewUserErrorID(ctx.CallbackQuery.From.Id)
		telegram.LogErrorWithID("Failed to download youtube media", errorID, err, "videoID", data[1])
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: telegram.BuildErrorReportMessage(i18n, "youtube-error-summary", errorID), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML, ReplyMarkup: telegram.ErrorReportKeyboard(i18n)})
		return nil
	}
	if cleanup != nil {
		defer cleanup()
	}
	_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: i18n("uploading"), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML})
	action := chatActionUploadVoice
	if data[0] == "_vid" {
		action = chatActionUploadVideo
	}
	_, _ = b.SendChatActionWithContext(context.Background(), chat.Id, action, nil)
	caption := fmt.Sprintf("<b>%s:</b> %s", video.Author, video.Title)
	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-%s_%s", video.Author, video.Title))
	thumbnail, _ := downloader.FetchThumbnail(lifecycle.ShutdownContext(), youtube.ThumbnailURL(video), downloader.ThumbnailOptions{Filename: filename})
	var sent *gotgbot.Message
	switch data[0] {
	case "_aud":
		waitForMediaSendSlot(chat.Id, telegram.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		sent, err = b.SendAudioWithContext(context.Background(), chat.Id, gotgbot.InputFileByReader(filename, mediaFile), &gotgbot.SendAudioOpts{
			Caption:         caption,
			ParseMode:       gotgbot.ParseModeHTML,
			Performer:       video.Author,
			Title:           video.Title,
			Thumbnail:       thumbnail,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: replyToMessageID},
		})
	case "_vid":
		waitForMediaSendSlot(chat.Id, telegram.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		sent, err = b.SendVideoWithContext(context.Background(), chat.Id, gotgbot.InputFileByReader(filename, mediaFile), &gotgbot.SendVideoOpts{
			Caption:           caption,
			ParseMode:         gotgbot.ParseModeHTML,
			SupportsStreaming: true,
			Width:             int64(video.Formats.Itag(itag)[0].Width),
			Height:            int64(video.Formats.Itag(itag)[0].Height),
			Thumbnail:         thumbnail,
			ReplyParameters:   &gotgbot.ReplyParameters{MessageId: replyToMessageID},
		})
	}
	if err != nil {
		errorID := telegram.NewUserErrorID(ctx.CallbackQuery.From.Id)
		telegram.LogErrorWithID("Couldn't send youtube media", errorID, err, "format", data[0], "videoID", data[1])
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: telegram.BuildErrorReportMessage(i18n, "youtube-error-summary", errorID), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML, ReplyMarkup: telegram.ErrorReportKeyboard(i18n)})
		return nil
	}
	_, _ = b.DeleteMessageWithContext(context.Background(), chat.Id, messageID, nil)
	if replyToMessageID != messageID {
		deleteLinkMessageIfEnabled(b, chat, replyToMessageID)
	}
	if cacheErr := downloader.SetYoutubeCache(sent, data[1], itag); cacheErr != nil {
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
			Text: telegram.StripTags(i18n(failedKey)), ShowAlert: true,
		})
		return nil
	}
	requestedUser, _ := strconv.Atoi(data[3])
	if requestedUser == 0 || !telegram.IsCallbackOwner(ctx.CallbackQuery, int64(requestedUser)) {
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
				Text: telegram.StripTags(i18n(failedKey)), ShowAlert: true,
			})
			return nil
		}
		if !ok {
			if !referral.IsUnlocked(int64(requestedUser)) {
				_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
					Text: telegram.StripTags(i18n("video-too-large-full-locked", map[string]any{"required": referral.RequiredReferrals})), ShowAlert: true,
				})
			} else {
				_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
					Text: telegram.StripTags(i18n("video-too-large-full-quota", map[string]any{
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
		RichMessage: &gotgbot.InputRichMessage{Html: telegram.RichHTML(i18n("downloading"))},
		ChatId:      chat.Id,
		MessageId:   noticeMessageID,
	})

	postURL := fmt.Sprintf("https://x.com/i/web/status/%s", data[1])
	cfg := mediaConfig(chat)
	postInfo := processMedia(postURL, downloader.Options{
		BotPremium:       b.IsPremium,
		ForceSmallVideos: !big,
		ForceBigVideos:   big,
	})
	defer func() {
		if postInfo.Cleanup != nil {
			postInfo.Cleanup()
		}
	}()

	if !postInfo.Deliverable() {
		slog.Warn("variantDownloadCallback: no media downloaded",
			"postURL", postURL, "big", big, "status", postInfo.Status)
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
			RichMessage: &gotgbot.InputRichMessage{Html: telegram.RichHTML(i18n(failedKey))},
			ChatId:      chat.Id,
			MessageId:   noticeMessageID,
		})
		return nil
	}

	if len(postInfo.Medias) > 0 && !prepareCaption(&postInfo, postURL, i18n) {
		return nil
	}

	ctx.EffectiveMessage = &gotgbot.Message{
		MessageId: replyToMessageID,
		Chat:      chat,
		From:      &gotgbot.User{Id: ctx.CallbackQuery.From.Id},
	}
	if result := (*downloadFlight)(nil).sendMedia(b, ctx, postInfo, postURL, i18n, cfg.Caption); result.Complete() {
		success = true
		_, _ = b.DeleteMessageWithContext(context.Background(), chat.Id, noticeMessageID, nil)
	} else {
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
			RichMessage: &gotgbot.InputRichMessage{Html: telegram.RichHTML(i18n(failedKey))},
			ChatId:      chat.Id,
			MessageId:   noticeMessageID,
		})
	}
	return nil
}

func trySendCachedYoutubeMedia(ctx *ext.Context, b *gotgbot.Bot, id, format string, itag int, replyToMessageID int64) (bool, error) {
	file, found, err := downloader.GetYoutubeCache(id, format, itag)
	if err != nil || !found {
		return false, err
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	reply := &gotgbot.ReplyParameters{MessageId: replyToMessageID}
	switch format {
	case "audio":
		waitForMediaSendSlot(chat.Id, telegram.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		_, err = b.SendAudioWithContext(context.Background(), chat.Id, gotgbot.InputFileByID(file.FileID), &gotgbot.SendAudioOpts{Caption: file.Caption, ParseMode: gotgbot.ParseModeHTML, ReplyParameters: reply})
	case "video":
		waitForMediaSendSlot(chat.Id, telegram.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		_, err = b.SendVideoWithContext(context.Background(), chat.Id, gotgbot.InputFileByID(file.FileID), &gotgbot.SendVideoOpts{Caption: file.Caption, ParseMode: gotgbot.ParseModeHTML, ReplyParameters: reply})
	}
	return err == nil, err
}
