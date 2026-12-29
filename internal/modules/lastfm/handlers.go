// Package lastfm implements Last.fm features including scrobbling and collages.
package lastfm

import (
	"fmt"
	"html"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	callbackquery "github.com/PaulSonOfLars/gotgbot/v2/ext/handlers/filters/callbackquery"

	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/middleware"
	lastFMAPI "github.com/ruizlenato/smudgelord/internal/modules/lastfm/api"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/telegram/conversation"
)

var lastFM = lastFMAPI.Init()

func getErrorMessage(err error, i18n func(string, ...map[string]any) string, userID int64) string {
	switch {
	case strings.Contains(err.Error(), "no recent tracks"):
		return i18n("no-scrobbled-yet")
	case strings.Contains(err.Error(), "lastFM error"):
		errorID := telegram.NewUserErrorID(userID)
		telegram.LogErrorWithID("LastFM API returned an error", errorID, err, "userID", userID)
		return i18n("lastfm-error-with-id", telegram.ErrorI18nArgs(errorID))
	default:
		errorID := telegram.NewUserErrorID(userID)
		telegram.LogErrorWithID("Failed to load LastFM data", errorID, err, "userID", userID)
		return i18n("lastfm-error-with-id", telegram.ErrorI18nArgs(errorID))
	}
}

func sendLastfmMessage(b *gotgbot.Bot, ctx *ext.Context, methodType string) error {
	if ctx.EffectiveMessage == nil {
		return nil
	}

	i18n := localization.Get(ctx)
	text, isError := lastfm(ctx, methodType, i18n, "")
	opts := &gotgbot.SendMessageOpts{
		ParseMode: gotgbot.ParseModeHTML,
		LinkPreviewOptions: &gotgbot.LinkPreviewOptions{
			PreferLargeMedia: true,
			ShowAboveText:    true,
		},
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
	}
	if isError {
		opts.ReplyMarkup = telegram.ErrorReportKeyboard(i18n)
	}
	_, _ = b.SendMessage(ctx.EffectiveMessage.Chat.Id, text, opts)

	return nil
}

func LastfmInline(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.ChosenInlineResult == nil {
		return nil
	}

	i18n := localization.Get(ctx)
	lastFMUsername, err := getUserLastFMUsername(ctx.ChosenInlineResult.From.Id)
	if err != nil || lastFMUsername == "" {
		_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
			Text:            i18n("lastfm-username-not-found-inline"),
			InlineMessageId: ctx.ChosenInlineResult.InlineMessageId,
			ParseMode:       gotgbot.ParseModeHTML,
		})
		return nil
	}

	text, isError := lastfm(ctx, ctx.ChosenInlineResult.ResultId, i18n, lastFMUsername)
	opts := &gotgbot.EditMessageTextOpts{
		InlineMessageId: ctx.ChosenInlineResult.InlineMessageId,
		ParseMode:       gotgbot.ParseModeHTML,
		LinkPreviewOptions: &gotgbot.LinkPreviewOptions{
			PreferLargeMedia: true,
			ShowAboveText:    true,
		},
	}
	if isError {
		opts.ReplyMarkup = telegram.ErrorReportKeyboard(i18n)
	}
	opts.Text = text
	_, _, _ = b.EditMessageText(opts)

	return nil
}

func lastfm(ctx *ext.Context, methodType string, i18n func(string, ...map[string]any) string, lastFMUsername string) (string, bool) {
	if ctx.EffectiveUser == nil {
		return i18n("lastfm-username-not-found"), false
	}

	if lastFMUsername == "" {
		var err error
		lastFMUsername, err = getUserLastFMUsername(ctx.EffectiveUser.Id)
		if err != nil {
			return i18n("lastfm-username-not-found"), false
		}
	}

	recentTracks, err := lastFM.GetRecentTrack(methodType, lastFMUsername)
	if err != nil {
		return getErrorMessage(err, i18n, ctx.EffectiveUser.Id), true
	}

	text := fmt.Sprintf("<a href='%s'>\u200c</a>", html.EscapeString(recentTracks.Image))
	text += i18n("lastfm-playing", map[string]any{
		"nowplaying":     fmt.Sprintf("%v", recentTracks.Nowplaying),
		"lastFMUsername": html.EscapeString(lastFMUsername),
		"firstName":      html.EscapeString(ctx.EffectiveUser.FirstName),
		"playcount":      recentTracks.Playcount,
	})

	switch methodType {
	case "track":
		text += fmt.Sprintf("\n\n<b>%s</b> - %s", html.EscapeString(recentTracks.Artist), html.EscapeString(recentTracks.Track))
		if recentTracks.Trackloved {
			text += " ❤️"
		}
	case "album":
		text += fmt.Sprintf("\n\n<b>%s</b> - %s", html.EscapeString(recentTracks.Artist), html.EscapeString(recentTracks.Album))
	case "artist":
		text += fmt.Sprintf("\n\n🎙<b>%s</b>", html.EscapeString(recentTracks.Artist))
	}

	return text, false
}

func Load(dispatcher *ext.Dispatcher, manager *conversation.Manager) {
	dispatcher.AddHandler(handlers.NewCommand("setuser", func(b *gotgbot.Bot, ctx *ext.Context) error {
		return setUserHandler(manager, b, ctx)
	}))
	dispatcher.AddHandler(middleware.NewDisableableCommand("lastfm", musicHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("lmu", musicHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("lt", musicHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("np", musicHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("album", albmHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("alb", albmHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("lalb", albmHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("artist", artistHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("art", artistHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("lart", artistHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("collage", collageHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("lfmcol"), collageCallbackHandler))

	telegram.SaveHelp("lastfm")
}
