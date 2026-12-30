package medias

import (
	"context"
	"fmt"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/modules/referral"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

func noMediaMessage(i18n func(string, ...map[string]any) string, postInfo downloader.PostInfo) string {
	switch postInfo.Status {
	case downloader.PostUnavailable:
		switch strings.ToLower(strings.TrimSpace(postInfo.UnavailableReason)) {
		case "private":
			return i18n("media-unavailable-private")
		case "geoblocked":
			return i18n("media-unavailable-geoblocked")
		case "disk-space":
			return i18n("media-storage-full")
		case "age-restricted":
			return i18n("media-unavailable-age-restricted")
		}
		return i18n("media-unavailable")
	case downloader.PostTooLarge:
		if postInfo.FileTooLargeSize > 0 {
			return i18n("video-too-large-with-size", map[string]any{"size": utils.FormatBytes(postInfo.FileTooLargeSize)})
		}
		return i18n("video-too-large")
	case downloader.PostNoMedia:
		return i18n("no-media-found")
	default:
		if downloader.ClassifyMediaError(postInfo.Err) == downloader.MediaErrorUnsupported {
			return i18n("unsupported-link")
		}
		return i18n("media-error")
	}
}

func noMediaSupportKeyboard(i18n func(string, ...map[string]any) string) gotgbot.InlineKeyboardMarkup {
	return gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{
		Text: i18n("problem-report-button"),
		Url:  telegram.SupportGroupURL,
	}}}}
}

func handleNoMediaNotice(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, i18n func(string, ...map[string]any) string, showErrors bool) {
	if downloader.ClassifyMediaError(postInfo.Err) == downloader.MediaErrorCanceled {
		return
	}
	chatType := ctx.EffectiveMessage.Chat.Type

	switch postInfo.Status {
	case downloader.PostTooLarge:
		html := telegram.RichHTML(noMediaMessage(i18n, postInfo))

		target := telegram.EphemeralTargetForMessage(ctx.EffectiveMessage)
		requestedUserID := target.RecipientUserID
		canOfferButtons := postInfo.ID != "" && requestedUserID != 0
		var callbackReplyID int64
		if telegram.IsPrivateChat(&target.Chat) {
			callbackReplyID = ctx.EffectiveMessage.MessageId
		}

		bigSectionShown := false
		if canOfferButtons && postInfo.FileTooLargeSize > 0 && postInfo.FileTooLargeSize <= downloader.MaxBigVideoSize {
			status := referral.GetBigVideoStatus(requestedUserID)
			switch {
			case status.CanDownload():
				html += "\n<hr/>\n" + telegram.RichHTML(i18n("video-too-large-full-quality", map[string]any{
					"size":         utils.FormatBytes(postInfo.FileTooLargeSize),
					"daily":        status.DailyRemaining,
					"daily-quota":  referral.BigVideoDailyQuota,
					"weekly":       status.WeeklyRemaining,
					"weekly-quota": referral.BigVideoWeeklyQuota,
				}))
				callbackData := fmt.Sprintf("_bvid|%s|%d|%d", postInfo.ID, callbackReplyID, requestedUserID)
				html += "\n" + telegram.RichMessageButtonRow(telegram.RichMessageButton(i18n("full-quality-download-button",
					map[string]any{"size": utils.FormatBytes(postInfo.FileTooLargeSize)}), "primary", "callback_data", "data", callbackData))
			case status.Unlocked():
				html += "\n<hr/>\n" + telegram.RichHTML(i18n("video-too-large-full-quota", map[string]any{
					"daily-quota":  referral.BigVideoDailyQuota,
					"weekly-quota": referral.BigVideoWeeklyQuota,
				}))
			default:
				html += "\n<hr/>\n" + telegram.RichHTML(i18n("video-too-large-full-locked",
					map[string]any{"required": referral.RequiredReferrals}))
				html += "\n" + telegram.RichMessageButtonRow(telegram.RichMessageButton(i18n("referral-unlock-button", map[string]any{
					"count":    status.Referrals,
					"required": referral.RequiredReferrals,
				}), "primary", "callback_data", "data", "_refpnl"))
			}
			html += "\n" + telegram.RichMessageButtonRow(telegram.RichMessageButton(i18n("donation-button"), "success", "url", "url", fmt.Sprintf("https://t.me/%s?start=donate", b.Username)))
			bigSectionShown = true
		}

		if postInfo.FileTooLargeAlternativeSize > 0 {
			html += "\n<hr/>\n" + telegram.RichHTML(i18n("video-too-large-alternative",
				map[string]any{"size": utils.FormatBytes(postInfo.FileTooLargeAlternativeSize)}))
			if canOfferButtons {
				callbackData := fmt.Sprintf("_qvid|%s|%d|%d", postInfo.ID, callbackReplyID, requestedUserID)
				html += "\n" + telegram.RichMessageButtonRow(telegram.RichMessageButton(i18n("download-small-variant-button"), "primary", "callback_data", "data", callbackData))
			}
		}

		if !bigSectionShown {
			html += "\n" + telegram.RichMessageButtonRow(telegram.RichMessageButton(i18n("donation-button"), "success", "url", "url", fmt.Sprintf("https://t.me/%s?start=donate", b.Username)))
		}

		if err := telegram.SendEphemeralRich(context.Background(), b, target, telegram.PrivateOnly, gotgbot.InputRichMessage{Html: html}, &gotgbot.SendRichMessageOpts{
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		}); err != nil {
			telegram.SendPrivateStartHint(context.Background(), b, target, i18n)
		}
	case downloader.PostUnavailable:
		if !telegram.IsGroupLikeChat(chatType) || showErrors || (postInfo.UnavailableReason != "" && postInfo.UnavailableReason != "private") {
			sendNoMediaNotice(b, ctx, postInfo, i18n)
		}
	case downloader.PostFailed:
		if !telegram.IsGroupLikeChat(chatType) || showErrors {
			sendNoMediaNotice(b, ctx, postInfo, i18n)
		}
	}
}

func sendNoMediaNotice(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, i18n func(string, ...map[string]any) string) {
	opts := &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
	}
	if !isAgeRestricted(postInfo) {
		opts.ReplyMarkup = noMediaSupportKeyboard(i18n)
	}
	_ = telegram.SendEphemeralText(context.Background(), b, telegram.EphemeralTargetForMessage(ctx.EffectiveMessage), telegram.PublicFallbackForNonPersonalContent, noMediaMessage(i18n, postInfo), opts)
}

func isAgeRestricted(postInfo downloader.PostInfo) bool {
	return postInfo.Status == downloader.PostUnavailable && strings.EqualFold(strings.TrimSpace(postInfo.UnavailableReason), "age-restricted")
}
