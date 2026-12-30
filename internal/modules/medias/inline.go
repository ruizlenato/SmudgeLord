package medias

import (
	"context"
	"fmt"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/metrics"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/telegram"
)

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
	if !postInfo.Deliverable() {
		var markup gotgbot.InlineKeyboardMarkup
		if !isAgeRestricted(postInfo) {
			markup = noMediaSupportKeyboard(i18n)
		}
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
			Text:            noMediaMessage(i18n, postInfo),
			InlineMessageId: inlineResult.InlineMessageId,
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyMarkup:     markup,
		})
		return nil
	}
	outcome := metrics.Failed
	defer func() { metrics.RecordDelivery(outcome) }()
	buttonText := i18n("open-link", map[string]any{"service": postInfo.Service})
	if len(postInfo.Medias) == 0 {
		text := inlineCaption(postInfo.Caption, 0, i18n)
		if text == "" {
			text = buttonText
		}
		_, _, err := b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
			Text:            text,
			InlineMessageId: inlineResult.InlineMessageId,
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyMarkup:     openLinkKeyboard(buttonText, inlineResult.Query),
		})
		if err == nil {
			outcome = metrics.Complete
		}
		return nil
	}
	postInfo.Caption = inlineCaption(postInfo.Caption, len(postInfo.Medias), i18n)

	uploaded, err := uploadMediaToLogChannel(context.Background(), b, postInfo.Medias[0], postInfo.InvertMedia)
	if err != nil {
		errorID := telegram.NewUserErrorID(inlineResult.From.Id)
		telegram.LogErrorWithID("Failed to upload media to log channel", errorID, err, "query", inlineResult.Query)
		sendInlineError(ctx, b, inlineResult.InlineMessageId, i18n, errorID)
		return nil
	}
	_, _ = b.DeleteMessageWithContext(context.Background(), uploaded.Chat.Id, uploaded.MessageId, nil)
	var media gotgbot.InputMedia
	if len(uploaded.Photo) > 0 {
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
		errorID := telegram.NewUserErrorID(inlineResult.From.Id)
		telegram.LogErrorWithID("Unable to determine inline media type", errorID, nil, "query", inlineResult.Query)
		sendInlineError(ctx, b, inlineResult.InlineMessageId, i18n, errorID)
		return nil
	}
	_, _, err = b.EditMessageMediaWithContext(context.Background(), media, &gotgbot.EditMessageMediaOpts{
		InlineMessageId: inlineResult.InlineMessageId,
		ReplyMarkup:     openLinkKeyboard(buttonText, inlineResult.Query),
	})
	if err != nil {
		errorID := telegram.NewUserErrorID(inlineResult.From.Id)
		telegram.LogErrorWithID("Failed to edit inline message media", errorID, err, "query", inlineResult.Query)
		sendInlineError(ctx, b, inlineResult.InlineMessageId, i18n, errorID)
	} else {
		outcome = metrics.Complete
	}
	return nil
}

func inlineCaption(caption string, mediaCount int, i18n func(string, ...map[string]any) string) string {
	suffix := ""
	if mediaCount > 1 {
		suffix = "\n\n" + i18n("media-multiple-items", map[string]any{"count": mediaCount})
	}
	return downloader.TruncateHTMLCaption(caption, suffix)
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
		return nil, fmt.Errorf("%w type: %T", downloader.ErrUnsupportedMedia, media)
	}
}

func sendInlineError(ctx *ext.Context, b *gotgbot.Bot, inlineID string, i18n func(string, ...map[string]any) string, errorID string) {
	_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
		Text:            telegram.BuildErrorReportMessage(i18n, "media-error-summary", errorID),
		InlineMessageId: inlineID,
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyMarkup:     telegram.ErrorReportKeyboard(i18n),
	})
}
