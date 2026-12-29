package lastfm

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/database/cache"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

var collageBuildState = struct {
	mu       sync.Mutex
	building map[int64]bool
}{
	building: make(map[int64]bool),
}

func tryStartCollageBuild(userID int64) bool {
	collageBuildState.mu.Lock()
	defer collageBuildState.mu.Unlock()

	if collageBuildState.building[userID] {
		return false
	}

	collageBuildState.building[userID] = true
	return true
}

func finishCollageBuild(userID int64) {
	collageBuildState.mu.Lock()
	delete(collageBuildState.building, userID)
	collageBuildState.mu.Unlock()
}

func musicHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	return sendLastfmMessage(b, ctx, "track")
}

func albmHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	return sendLastfmMessage(b, ctx, "album")
}

func artistHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	return sendLastfmMessage(b, ctx, "artist")
}

func collageHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil || ctx.EffectiveUser == nil {
		return nil
	}

	i18n := localization.Get(ctx)
	if !tryStartCollageBuild(ctx.EffectiveUser.Id) {
		_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("lastfm-collage-busy"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		})
		return nil
	}
	defer finishCollageBuild(ctx.EffectiveUser.Id)

	lastFMUsername, err := getUserLastFMUsername(ctx.EffectiveUser.Id)
	if err != nil || lastFMUsername == "" {
		_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("lastfm-username-not-found"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		})
		return nil
	}

	collageType := "album"
	period := "7day"
	gridSize := 3

	args := strings.Fields(strings.TrimSpace(ctx.EffectiveMessage.Text))
	typeAlbumAliases := parseAliasList(i18n("lastfm-collage-type-album-aliases"), []string{"album", "albums"})
	typeArtistAliases := parseAliasList(i18n("lastfm-collage-type-artist-aliases"), []string{"artist", "artists"})
	typeTrackAliases := parseAliasList(i18n("lastfm-collage-type-track-aliases"), []string{"track", "tracks"})
	period7dayAliases := parseAliasList(i18n("lastfm-collage-period-7day-aliases"), []string{"7day", "7d", "1w"})
	period1monthAliases := parseAliasList(i18n("lastfm-collage-period-1month-aliases"), []string{"1month", "1m"})
	period3monthAliases := parseAliasList(i18n("lastfm-collage-period-3month-aliases"), []string{"3month", "3m"})
	period6monthAliases := parseAliasList(i18n("lastfm-collage-period-6month-aliases"), []string{"6month", "6m"})
	period12monthAliases := parseAliasList(i18n("lastfm-collage-period-12month-aliases"), []string{"12month", "12m", "1y"})
	periodOverallAliases := parseAliasList(i18n("lastfm-collage-period-overall-aliases"), []string{"overall", "all"})
	periodUnitDayAliases := parseAliasList(i18n("lastfm-collage-period-unit-day-aliases"), []string{"d"})
	periodUnitWeekAliases := parseAliasList(i18n("lastfm-collage-period-unit-week-aliases"), []string{"w"})
	periodUnitMonthAliases := parseAliasList(i18n("lastfm-collage-period-unit-month-aliases"), []string{"m"})
	periodUnitYearAliases := parseAliasList(i18n("lastfm-collage-period-unit-year-aliases"), []string{"y"})

	if len(args) > 1 {
		for _, raw := range args[1:] {
			tok := strings.ToLower(strings.TrimSpace(raw))

			switch tok {
			case "album", "albums":
				collageType = "album"
				continue
			case "artist", "artists":
				collageType = "artist"
				continue
			case "track", "tracks":
				collageType = "track"
				continue
			case "7day", "7d", "1w":
				period = "7day"
				continue
			case "1month", "1m":
				period = "1month"
				continue
			case "3month", "3m":
				period = "3month"
				continue
			case "6month", "6m":
				period = "6month"
				continue
			case "12month", "12m", "1y":
				period = "12month"
				continue
			case "overall", "all":
				period = "overall"
				continue
			}

			if typeAlbumAliases[tok] {
				collageType = "album"
				continue
			}
			if typeArtistAliases[tok] {
				collageType = "artist"
				continue
			}
			if typeTrackAliases[tok] {
				collageType = "track"
				continue
			}
			if period7dayAliases[tok] {
				period = "7day"
				continue
			}
			if period1monthAliases[tok] {
				period = "1month"
				continue
			}
			if period3monthAliases[tok] {
				period = "3month"
				continue
			}
			if period6monthAliases[tok] {
				period = "6month"
				continue
			}
			if period12monthAliases[tok] {
				period = "12month"
				continue
			}
			if periodOverallAliases[tok] {
				period = "overall"
				continue
			}
			if mapped, ok := parseFlexiblePeriodToken(tok, periodUnitDayAliases, periodUnitWeekAliases, periodUnitMonthAliases, periodUnitYearAliases); ok {
				period = mapped
				continue
			}

			if strings.Contains(tok, "x") {
				parts := strings.SplitN(tok, "x", 2)
				if len(parts) == 2 {
					if n1, err1 := strconv.Atoi(parts[0]); err1 == nil {
						if n2, err2 := strconv.Atoi(parts[1]); err2 == nil && n2 == n1 {
							gridSize = n1
						}
					}
				}
				continue
			}

			if n, err := strconv.Atoi(tok); err == nil {
				gridSize = n
			}
		}

		if gridSize < 2 {
			gridSize = 2
		}
		if gridSize > 8 {
			gridSize = 8
		}
	}

	withText := true
	loadingMsg, _ := b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("lastfm-collage-generating"), &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
	})

	cacheKey := collageResultCacheKey(lastFMUsername, collageType, period, gridSize, withText)
	collageBytes, err := cache.GetCacheBytes(cacheKey)
	if err != nil || len(collageBytes) == 0 {
		collageBytes, err = buildLastFMCollage(collageType, period, lastFMUsername, gridSize, withText)
		if err == nil && len(collageBytes) > 0 {
			_ = cache.SetCacheBytes(cacheKey, collageBytes, 5*time.Minute)
		}
	}
	if err != nil {
		if loadingMsg != nil {
			_, _ = b.DeleteMessage(ctx.EffectiveMessage.Chat.Id, loadingMsg.MessageId, nil)
		}
		_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, i18n("lastfm-collage-error"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
			ReplyMarkup:     utils.ErrorReportKeyboard(i18n),
		})
		return nil
	}

	caption := formatCollageCaption(ctx.EffectiveUser.FirstName, ctx.EffectiveUser.Username, lastFMUsername, gridSize, collageType, period)

	_, err = b.SendPhotoWithContext(context.Background(), ctx.EffectiveMessage.Chat.Id, gotgbot.InputFileByReader("lastfm-collage.jpg", bytes.NewReader(collageBytes)), &gotgbot.SendPhotoOpts{
		Caption:         caption,
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		ReplyMarkup:     buildCollageKeyboard(ctx.EffectiveUser.Id, collageType, compactPeriodForCallback(period), gridSize, withText),
	})
	if loadingMsg != nil {
		_, _ = b.DeleteMessage(ctx.EffectiveMessage.Chat.Id, loadingMsg.MessageId, nil)
	}
	if err != nil {
		slog.Error("Couldn't send collage", "error", err.Error())
	}

	return nil
}

func collageCallbackHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}

	i18n := localization.Get(ctx)
	if !tryStartCollageBuild(ctx.CallbackQuery.From.Id) {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
			Text:      i18n("lastfm-collage-busy"),
			ShowAlert: true,
		})
		return nil
	}
	defer finishCollageBuild(ctx.CallbackQuery.From.Id)

	parts := strings.Split(ctx.CallbackQuery.Data, "|")
	if len(parts) != 7 {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
		return nil
	}

	ownerID, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
		return nil
	}
	if !telegram.IsCallbackOwner(ctx.CallbackQuery, ownerID) {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("denied-button-alert"), ShowAlert: true})
		return nil
	}

	collageType := parts[1]
	period := parts[2]
	periodUnitDayAliases := parseAliasList(i18n("lastfm-collage-period-unit-day-aliases"), []string{"d"})
	periodUnitWeekAliases := parseAliasList(i18n("lastfm-collage-period-unit-week-aliases"), []string{"w"})
	periodUnitMonthAliases := parseAliasList(i18n("lastfm-collage-period-unit-month-aliases"), []string{"m"})
	periodUnitYearAliases := parseAliasList(i18n("lastfm-collage-period-unit-year-aliases"), []string{"y"})

	if strings.HasPrefix(period, "rel:") {
		token := strings.TrimSpace(strings.TrimPrefix(period, "rel:"))
		mapped, ok := parseFlexiblePeriodToken(token, periodUnitDayAliases, periodUnitWeekAliases, periodUnitMonthAliases, periodUnitYearAliases)
		if !ok {
			_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("lastfm-collage-error-short"), ShowAlert: true})
			return nil
		}
		period = mapped
	}

	gridSize, err := strconv.Atoi(parts[4])
	if err != nil {
		gridSize = 3
	}
	withText := parts[5] == "1"
	action := parts[6]

	switch action {
	case "plus":
		gridSize++
	case "minus":
		gridSize--
	case "text":
		withText = !withText
	}

	if gridSize < 2 {
		gridSize = 2
	}
	if gridSize > 8 {
		gridSize = 8
	}

	username, err := getUserLastFMUsername(ownerID)
	if err != nil || username == "" {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("lastfm-username-not-found"), ShowAlert: true})
		return nil
	}

	cacheKey := collageResultCacheKey(username, collageType, period, gridSize, withText)
	collageBytes, err := cache.GetCacheBytes(cacheKey)
	if err != nil || len(collageBytes) == 0 {
		collageBytes, err = buildLastFMCollage(collageType, period, username, gridSize, withText)
		if err == nil && len(collageBytes) > 0 {
			_ = cache.SetCacheBytes(cacheKey, collageBytes, 5*time.Minute)
		}
	}
	if err != nil {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("lastfm-collage-error-short"), ShowAlert: true})
		return nil
	}

	caption := formatCollageCaption(ctx.CallbackQuery.From.FirstName, ctx.CallbackQuery.From.Username, username, gridSize, collageType, period)
	_, _, err = b.EditMessageMedia(gotgbot.InputMediaPhoto{
		Media:     gotgbot.InputFileByReader("lastfm-collage.jpg", bytes.NewReader(collageBytes)),
		Caption:   caption,
		ParseMode: gotgbot.ParseModeHTML,
	}, &gotgbot.EditMessageMediaOpts{
		ChatId:      ctx.CallbackQuery.Message.GetChat().Id,
		MessageId:   ctx.CallbackQuery.Message.GetMessageId(),
		ReplyMarkup: buildCollageKeyboard(ownerID, collageType, compactPeriodForCallback(period), gridSize, withText),
	})
	if err != nil {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("lastfm-collage-error-short"), ShowAlert: true})
		return nil
	}

	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
	return nil
}

func buildCollageKeyboard(userID int64, currentType, currentPeriod string, gridSize int, withText bool) gotgbot.InlineKeyboardMarkup {
	cb := func(action string) string {
		textFlag := "0"
		if withText {
			textFlag = "1"
		}
		return fmt.Sprintf("lfmcol|%s|%s|%d|%d|%s|%s", currentType, currentPeriod, userID, gridSize, textFlag, action)
	}

	plusBtn := gotgbot.InlineKeyboardButton{Text: "➕", CallbackData: cb("plus")}
	minusBtn := gotgbot.InlineKeyboardButton{Text: "➖", CallbackData: cb("minus")}
	if gridSize >= 8 {
		plusBtn.Style = gotgbot.KeyboardButtonStyleDanger
	}
	if gridSize <= 2 {
		minusBtn.Style = gotgbot.KeyboardButtonStyleDanger
	}

	toggleLabel := "🧼"
	if !withText {
		toggleLabel = "📝"
	}

	return gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{
		{
			plusBtn,
			minusBtn,
			{Text: toggleLabel, CallbackData: cb("text")},
		},
	}}
}
