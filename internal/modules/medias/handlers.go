// Package medias handles downloading and sending media from supported platforms.
package medias

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	callbackquery "github.com/PaulSonOfLars/gotgbot/v2/ext/handlers/filters/callbackquery"

	"github.com/ruizlenato/smudgelord/internal/database"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/metrics"
	"github.com/ruizlenato/smudgelord/internal/middleware"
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
	"github.com/ruizlenato/smudgelord/internal/telegram"
)

const (
	regexMedia            = `https?://(?:[a-z]{2}\.)?(?:m|vm|vt|www|mobile)?(?:\.)?(?:(?:instagram|twitter|x|tiktok|reddit|bsky|threads|xiaohongshu|xhslink|rednote|substack|pinterest|facebook)\.(?:com|net|app)|youtube\.com/shorts|fb\.watch)/(?:\S*)`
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
	for _, handler := range mediaHandlers {
		if handler.Pattern.MatchString(text) {
			started := time.Now()
			postInfo := handler.Handler(text, opts)
			postInfo.Service = handler.Name
			postInfo = postInfo.Normalized()
			outcome := metrics.Failed
			switch postInfo.Status {
			case downloader.PostReady:
				outcome = metrics.Complete
			case downloader.PostPartial:
				outcome = metrics.Partial
			case downloader.PostNoMedia, downloader.PostTooLarge:
				outcome = metrics.Skipped
			}
			metrics.RecordDownload(postInfo.Service, outcome, time.Since(started))
			return postInfo
		}
	}
	return downloader.NewErrorPostInfo("", downloader.ErrUnsupportedMedia)
}

func mediaDownloadHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	msg := ctx.EffectiveMessage
	if msg == nil {
		return nil
	}
	cfg := mediaConfig(msg.Chat)
	if !cfg.Auto && !telegram.IsPrivateChat(&msg.Chat) && !strings.HasPrefix(msg.Text, "/dl") {
		return nil
	}
	if !canPostInChat(b, &msg.Chat) {
		return nil
	}
	i18n := localization.Get(ctx)
	url, found := extractURL(msg.Text)
	if !found {
		_ = telegram.SendEphemeralText(context.Background(), b, telegram.EphemeralTargetForMessage(msg), telegram.PublicFallbackForNonPersonalContent, i18n("no-link-provided"), &gotgbot.SendMessageOpts{
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: msg.MessageId},
		})
		return nil
	}

	downloadAndSend(b, ctx, url, i18n, cfg)
	return nil
}

func downloadAndSend(b *gotgbot.Bot, ctx *ext.Context, url string, i18n func(string, ...map[string]any) string, cfg database.ChatMediaConfig) DeliveryResult {
	if ctx == nil || ctx.EffectiveMessage == nil {
		return DeliveryResult{Err: errMissingDeliveryMessage}
	}
	postInfo, flight, release, err := acquireSharedDelivery(lifecycle.ShutdownContext(), url, func() downloader.PostInfo {
		return processMedia(url, downloader.Options{BotPremium: b.User.IsPremium})
	})
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			slog.Error("Couldn't prepare shared media", "error", err)
		}
		return DeliveryResult{Err: err}
	}
	defer release()

	if !postInfo.Deliverable() {
		handleNoMediaNotice(b, ctx, postInfo, i18n, cfg.Errors)
		return undeliverablePost(postInfo)
	}

	if len(postInfo.Medias) > 0 {
		prepareCaption(&postInfo, url, i18n)
	}

	return flight.sendMedia(b, ctx, postInfo, url, i18n, cfg.Caption)
}

func Load(dispatcher *ext.Dispatcher) {
	dispatcher.AddHandler(handlers.NewInlineQuery(func(iq *gotgbot.InlineQuery) bool {
		return mediaRegex.MatchString(iq.Query)
	}, mediasInlineQuery))
	dispatcher.AddHandler(handlers.NewMessage(func(m *gotgbot.Message) bool {
		return m != nil && mediaRegex.MatchString(m.Text)
	}, mediaDownloadHandler))
	dispatcher.AddHandler(middleware.NewDisableableCommand("ytdl", youtubeDownloadHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_vid"), youtubeDownloadCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_aud"), youtubeDownloadCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_qvid"), variantDownloadCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_bvid"), variantDownloadCallback))
	dispatcher.AddHandler(handlers.NewMyChatMember(nil, myChatMemberHandler))

	telegram.SaveHelp("medias")
}
