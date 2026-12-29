package medias

import (
	"context"
	"fmt"
	"unicode/utf8"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/utils"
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
		errorID := telegram.NewUserErrorID(inlineResult.From.Id)
		telegram.LogErrorWithID("Failed to upload media to log channel", errorID, err, "query", inlineResult.Query)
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
		Text:            telegram.BuildErrorReportMessage(i18n, "media-error-summary", errorID),
		InlineMessageId: inlineID,
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyMarkup:     telegram.ErrorReportKeyboard(i18n),
	})
}
