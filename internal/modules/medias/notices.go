package medias

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/modules/referral"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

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
		Url:  telegram.SupportGroupURL,
	}}}}
}

func ephemeralParams(ctx *ext.Context) *gotgbot.EphemeralMessageParameters {
	if !telegram.IsGroupLikeChat(ctx.EffectiveMessage.Chat.Type) || ctx.EffectiveMessage.From == nil {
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
			html := telegram.RichHTML(text)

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
					html += "\n<hr/>\n" + telegram.RichHTML(i18n("video-too-large-full-quality", map[string]any{
						"size":         utils.FormatBytes(postInfo.FileTooLargeSize),
						"daily":        status.DailyRemaining,
						"daily-quota":  referral.BigVideoDailyQuota,
						"weekly":       status.WeeklyRemaining,
						"weekly-quota": referral.BigVideoWeeklyQuota,
					}))
					callbackData := fmt.Sprintf("_bvid|%s|%d|%d", postInfo.ID, ctx.EffectiveMessage.MessageId, requestedUserID)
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
				html += "\n" + telegram.RichMessageButtonRow(telegram.RichMessageButton(i18n("donation-button"), "success", "url", "url", fmt.Sprintf("https://t.me/%s?start=donate", b.User.Username)))
				bigSectionShown = true
			}

			if postInfo.FileTooLargeAlternativeSize > 0 {
				html += "\n<hr/>\n" + telegram.RichHTML(i18n("video-too-large-alternative",
					map[string]any{"size": utils.FormatBytes(postInfo.FileTooLargeAlternativeSize)}))
				if canOfferButtons {
					callbackData := fmt.Sprintf("_qvid|%s|%d|%d", postInfo.ID, ctx.EffectiveMessage.MessageId, requestedUserID)
					html += "\n" + telegram.RichMessageButtonRow(telegram.RichMessageButton(i18n("download-small-variant-button"), "primary", "callback_data", "data", callbackData))
				}
			}

			if !bigSectionShown {
				html += "\n" + telegram.RichMessageButtonRow(telegram.RichMessageButton(i18n("donation-button"), "success", "url", "url", fmt.Sprintf("https://t.me/%s?start=donate", b.User.Username)))
			}

			sendRichMessageWithEphemeralFallback(b, chatID, gotgbot.InputRichMessage{Html: html}, &gotgbot.SendRichMessageOpts{
				ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
				EphemeralMessageParameters: ephemeralParams(ctx),
			})
			return
		}
		if postInfo.Unavailable {
			if telegram.IsGroupLikeChat(chatType) && postInfo.UnavailableReason == "" && !getMediasErrors(chatID) {
				return
			}
			sendNoMediaNotice(b, ctx, postInfo, i18n)
		}
		return
	}

	if telegram.IsGroupLikeChat(chatType) && !getMediasErrors(chatID) {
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
