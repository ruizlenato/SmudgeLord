// Package twitter implements a Twitter/X media downloader.
package twitter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/database/cache"
	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	twitterAPIURL   = "https://twitter.com/i/api/graphql/2ICDjqPd81tulZcYrtpTuQ/TweetResultByRestId"
	guestTokenURL   = "https://api.twitter.com/1.1/guest/activate.json"
	fxTwitterAPIURL = "https://api.fxtwitter.com/2/thread/"
	vxTwitterAPIURL = "https://api.vxtwitter.com/status/"
)

var (
	defaultHeaders = map[string]string{
		"Authorization":             "Bearer AAAAAAAAAAAAAAAAAAAAANRILgAAAAAAnNwIzUejRCOuH5E6I8xnZz4puTs%3D1Zv7ttfk8LF81IUq16cHjhLTvJu4FA33AGWWjCpTnA",
		"x-twitter-client-language": "en",
		"x-twitter-active-user":     "yes",
		"content-type":              "application/json",
	}

	embedAPIHeaders = map[string]string{
		"User-Agent": "SmudgeLord/1.0",
		"Accept":     "application/json",
	}

	postIDRegex = regexp.MustCompile(`.*(?:twitter|x).com/.+status/([A-Za-z0-9]+)`)
)

func Handle(text string, opts downloader.Options) downloader.PostInfo {
	handler := &Handler{forceSmallVideos: opts.ForceSmallVideos, forceBigVideos: opts.ForceBigVideos}
	if !handler.setPostID(text) {
		return downloader.PostInfo{}
	}

	key := downloader.TwitterMediaCacheKey(handler.postID, opts)
	if postInfo, found, err := downloader.GetMediaCache(key); err == nil && found {
		return postInfo
	}

	twitterData, reason := handler.getTwitterData()
	switch reason {
	case "private":
		return downloader.NewErrorPostInfo(handler.postID, downloader.ErrPrivateMedia)
	case "deleted":
		return downloader.NewUnavailablePostInfo(handler.postID)
	}
	var failure error
	if twitterData != nil {
		handler.username = (*twitterData).Data.TweetResult.Core.UserResults.Result.Legacy.ScreenName
		post, cleanup := handler.processTwitterAPI(twitterData)
		if !retryTwitterDownload(post, cleanup) {
			post.Cleanup = downloader.CombineCleanups(post.Cleanup, cleanup)
			return key.Bind(post)
		}
		failure = post.Err
	}
	for _, fetch := range []func() *FxTwitterAPIData{handler.getFxTwitterData, handler.getVxTwitterData, handler.getSaveTwitterData} {
		if err := lifecycle.ShutdownContext().Err(); err != nil {
			return downloader.NewErrorPostInfo(handler.postID, err)
		}
		data := fetch()
		if data == nil {
			continue
		}
		if data.Tweet.Type == "tombstone" {
			switch data.Tweet.Reason {
			case "private":
				return downloader.NewErrorPostInfo(handler.postID, downloader.ErrPrivateMedia)
			case "deleted":
				return downloader.NewUnavailablePostInfo(handler.postID)
			}
			if reason == "" {
				reason = "unavailable"
			}
			continue
		}
		handler.username = data.Tweet.Author.ScreenName
		post, cleanup := handler.processFxTwitterAPI(data)
		if !retryTwitterDownload(post, cleanup) {
			post.Cleanup = downloader.CombineCleanups(post.Cleanup, cleanup)
			return key.Bind(post)
		}
		failure = post.Err
	}
	if failure != nil {
		return downloader.NewErrorPostInfo(handler.postID, failure)
	}
	switch reason {
	case "age-restricted":
		return downloader.NewUnavailablePostInfoWithReason(handler.postID, reason)
	case "unavailable":
		return downloader.NewUnavailablePostInfo(handler.postID)
	default:
		return downloader.NewErrorPostInfo(handler.postID, errors.New("no Twitter provider returned post data"))
	}
}

func retryTwitterDownload(post downloader.PostInfo, cleanup func()) bool {
	if post.Status != downloader.PostFailed || errors.Is(post.Err, context.Canceled) {
		return false
	}
	if cleanup != nil {
		cleanup()
	}
	return true
}

func (h *Handler) setPostID(url string) bool {
	if matches := postIDRegex.FindStringSubmatch(url); len(matches) == 2 {
		h.postID = matches[1]
		return true
	}
	return false
}

type MediaUnavailableError struct {
	Status string
	Reason string
}

func (e *MediaUnavailableError) Error() string {
	return fmt.Sprintf("media unavailable: %s (%s)", e.Status, e.Reason)
}

func (h *Handler) collectionFailure(c downloader.MediaCollection) (downloader.PostInfo, bool) {
	switch downloader.ClassifyMediaError(c.Err) {
	case downloader.MediaErrorCanceled, downloader.MediaErrorTooLarge, downloader.MediaErrorDiskSpace:
		return downloader.NewErrorPostInfo(h.postID, c.Err), true
	}
	return downloader.PostInfo{}, false
}

func (h *Handler) processTwitterAPI(twitterData *TwitterAPIData) (downloader.PostInfo, func()) {
	var invertMedia bool

	allTweetMedia := (*twitterData).Data.TweetResult.Legacy.ExtendedEntities.Media
	if quotedStatusResult := (*twitterData).Data.TweetResult.QuotedStatusResult; len(allTweetMedia) == 0 && quotedStatusResult != nil && quotedStatusResult.Legacy != nil {
		if quotedStatusResult.Legacy.ExtendedEntities.Media != nil {
			invertMedia = true
			allTweetMedia = quotedStatusResult.Legacy.ExtendedEntities.Media
		}
	}

	mediaCount := len(allTweetMedia)
	if mediaCount == 0 {
		slog.Debug("No media found in tweet",
			"Post Info", []string{h.username, h.postID})
		return downloader.NewNoMediaPostInfo(h.postID), nil
	}

	results := downloader.DownloadAllMedia(allTweetMedia, func(_ int, twitterMedia Media) (gotgbot.InputMedia, func(), error) {
		if twitterMedia.ExtMediaAvailability.Status != "" && twitterMedia.ExtMediaAvailability.Status != "Available" {
			return nil, nil, &MediaUnavailableError{
				Status: twitterMedia.ExtMediaAvailability.Status,
				Reason: twitterMedia.ExtMediaAvailability.Reason,
			}
		}
		return h.downloadMedia(twitterMedia, true)
	})

	collection := downloader.CollectMediaResults(results, downloader.AllowPartialUnlessSizeOrDisk)
	if failure, failed := h.collectionFailure(collection); failed {
		collection.Cleanup()
		return failure, nil
	}
	var unavailable *MediaUnavailableError
	for _, result := range collection.Failures {
		if unavailable == nil {
			errors.As(result.Err, &unavailable)
		}
		slog.Info("Failed to download tweet media", "Post", h.postID, "Index", result.Index, "Error", result.Err)
	}
	if len(collection.Medias) == 0 {
		if unavailable != nil {
			post := downloader.NewUnavailablePostInfoWithReason(h.postID, unavailable.Reason)
			post.Err = collection.FailureError()
			return post, nil
		}
		return downloader.NewErrorPostInfo(h.postID, collection.FailureError()), nil
	}
	article, articleCleanups, articleIncomplete := h.tryBuildReplyArticle(twitterData, collection.Medias)
	cleanups := append([]func(){collection.Cleanup}, articleCleanups...)
	return downloader.NewMediaPostInfo(downloader.PostInfo{
		Medias:      collection.Medias,
		ID:          h.postID,
		Caption:     getTweetCaption(twitterData),
		InvertMedia: invertMedia,
		Article:     article,
		Err:         collection.FailureError(),
	}, collection.Incomplete || articleIncomplete), downloader.CombineCleanups(cleanups...)
}

func (h *Handler) downloadResultMedia(result Result) ([]gotgbot.InputMedia, []func(), bool) {
	if result.Legacy == nil || len(result.Legacy.ExtendedEntities.Media) == 0 {
		return nil, nil, false
	}
	results := downloader.DownloadAllMedia(result.Legacy.ExtendedEntities.Media, func(_ int, m Media) (gotgbot.InputMedia, func(), error) {
		if m.ExtMediaAvailability.Status != "" && m.ExtMediaAvailability.Status != "Available" {
			return nil, nil, &MediaUnavailableError{Status: m.ExtMediaAvailability.Status, Reason: m.ExtMediaAvailability.Reason}
		}
		return h.downloadMedia(m, false)
	})
	collection := downloader.CollectMediaResults(results, downloader.AllowPartial)
	for _, res := range collection.Failures {
		if res.Err != nil {
			slog.Info("Failed to download referenced tweet media",
				"Post Info", []string{h.username, h.postID},
				"Media Count", res.Index, "Error", res.Err.Error())
		}
	}
	return collection.Medias, []func(){collection.Cleanup}, collection.Incomplete
}

func writeTweetHeaderAndText(sb *strings.Builder, tweet Result) {
	fmt.Fprintf(sb, "<p><b><a href=\"https://x.com/%s\">%s</a> (<code>@%s</code>)</b></p>\n",
		tweet.Core.UserResults.Result.Legacy.ScreenName,
		escapeText(tweet.Core.UserResults.Result.Legacy.Name),
		escapeText(tweet.Core.UserResults.Result.Legacy.ScreenName))
	text := cleanText(tweet.Legacy.FullText, tweet.Legacy)
	if tweet.NoteTweet != nil {
		text = tweet.NoteTweet.NoteTweetResults.Result.Text
	}
	downloader.AppendCaptionParagraph(sb, escapeText(text))
}

func (h *Handler) tryBuildReplyArticle(mainData *TwitterAPIData, mainMedias []gotgbot.InputMedia) (*downloader.ArticleContent, []func(), bool) {
	tweet := (*mainData).Data.TweetResult.Result
	if tweet.Legacy == nil {
		return nil, nil, false
	}

	var (
		parentResult       Result
		parentMedias       []gotgbot.InputMedia
		parentCleanups     []func()
		incomplete         bool
		quoteMediaPromoted bool
	)

	if quoted := tweet.QuotedStatusResult; quoted != nil && quoted.Legacy != nil && quoted.Core.UserResults.Result.Legacy != nil {
		parentResult = quoted.Result
		if len(tweet.Legacy.ExtendedEntities.Media) > 0 {
			quotedHandler := &Handler{username: parentResult.Core.UserResults.Result.Legacy.ScreenName, postID: parentResult.RestID}
			parentMedias, parentCleanups, incomplete = quotedHandler.downloadResultMedia(parentResult)
		} else {
			quoteMediaPromoted = true
		}
	} else {
		return nil, nil, false
	}

	var htmlBuilder strings.Builder
	var mediaList []gotgbot.InputRichMessageMedia

	writeTweetHeaderAndText(&htmlBuilder, tweet)

	if !quoteMediaPromoted {
		mediaList = downloader.AppendRichMedia(&htmlBuilder, mainMedias, 1)
	}

	htmlBuilder.WriteString("<blockquote>\n")

	writeTweetHeaderAndText(&htmlBuilder, parentResult)

	if quoteMediaPromoted {
		mediaList = downloader.AppendRichMedia(&htmlBuilder, mainMedias, 1)
	} else {
		mediaList = append(mediaList, downloader.AppendRichMedia(&htmlBuilder, parentMedias, len(mediaList)+1)...)
	}

	htmlBuilder.WriteString("</blockquote>\n")

	return &downloader.ArticleContent{HTML: htmlBuilder.String(), Media: mediaList}, parentCleanups, incomplete
}

const maxVideoSize int64 = 500 * 1024 * 1024 // 500MB

type videoVariantRef struct {
	url     string
	bitrate int
}

type sizeProber func(url string) (int64, error)

func probeVideoVariants(variants []videoVariantRef, probe sizeProber, maxSize int64) (bestURL string, bestSize int64, fitURL string, fitSize int64) {
	sort.SliceStable(variants, func(i, j int) bool {
		return variants[i].bitrate > variants[j].bitrate
	})

	for _, v := range variants {
		size, err := probe(v.url)
		if err != nil || size <= 0 {
			continue
		}
		if bestURL == "" {
			bestURL, bestSize = v.url, size
		}
		if fitURL == "" && size <= maxSize {
			fitURL, fitSize = v.url, size
		}
		if bestURL != "" && fitURL != "" {
			break
		}
	}
	return bestURL, bestSize, fitURL, fitSize
}

func (h *Handler) selectVideoVariant(variants []videoVariantRef) (string, error) {
	return selectVideoVariant(variants, h.forceSmallVideos, h.forceBigVideos, downloader.FetchSizeFromURL)
}

func selectVideoVariant(variants []videoVariantRef, forceSmall, forceBig bool, probe sizeProber) (string, error) {
	maxSize := maxVideoSize
	if forceBig {
		maxSize = downloader.MaxBigVideoSize
	}
	bestURL, bestSize, fitURL, fitSize := probeVideoVariants(variants, probe, maxSize)
	switch {
	case bestURL == "":
		return "", errors.New("no downloadable video variant available")
	case bestSize <= maxSize:
		return bestURL, nil
	case forceSmall && fitURL != "":
		return fitURL, nil
	case fitURL != "":
		return "", downloader.NewFileTooLargeErrorWithAlternative(bestSize, maxSize, fitSize)
	default:
		return "", downloader.NewFileTooLargeError(bestSize, maxSize)
	}
}

func videoVariantRefsFromAPI(twitterMedia Media) []videoVariantRef {
	refs := make([]videoVariantRef, 0, len(twitterMedia.VideoInfo.Variants))
	var hlsURL string
	for _, v := range twitterMedia.VideoInfo.Variants {
		switch {
		case strings.EqualFold(v.ContentType, "video/mp4"):
			refs = append(refs, videoVariantRef{url: v.URL, bitrate: v.Bitrate})
		case strings.Contains(strings.ToLower(v.ContentType), "mpegurl") && hlsURL == "":
			hlsURL = v.URL
		}
	}
	if len(refs) == 0 && hlsURL != "" {
		refs = append(refs, videoVariantRef{url: hlsURL})
	}
	return refs
}

func videoVariantRefsFromFx(twitterMedia FxTwitterMedia) []videoVariantRef {
	refs := make([]videoVariantRef, 0, len(twitterMedia.Formats))
	for _, f := range twitterMedia.Formats {
		if f.Container != "mp4" {
			continue
		}
		refs = append(refs, videoVariantRef{url: f.URL, bitrate: f.Bitrate})
	}
	if len(refs) == 0 {
		refs = append(refs, videoVariantRef{url: twitterMedia.URL})
	}
	return refs
}

func (h *Handler) downloadMedia(twitterMedia Media, showCaptionAbove bool) (gotgbot.InputMedia, func(), error) {
	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Twitter_%s_%s", h.username, h.postID))

	if slices.Contains([]string{"animated_gif", "video"}, twitterMedia.Type) {
		videoURL, err := h.selectVideoVariant(videoVariantRefsFromAPI(twitterMedia))
		if err != nil {
			return nil, nil, err
		}

		stream, cleanup, err := downloader.FetchStreamFromURL(videoURL)
		if err != nil {
			return nil, nil, err
		}

		videoMedia := &gotgbot.InputMediaVideo{
			Media:                 downloader.InputFileFromReader(filename, stream),
			ShowCaptionAboveMedia: showCaptionAbove,
			Width:                 int64(twitterMedia.OriginalInfo.Width),
			Height:                int64(twitterMedia.OriginalInfo.Height),
			SupportsStreaming:     true,
		}

		videoMedia.Thumbnail = h.downloadThumbnail(twitterMedia.MediaURLHTTPS, filename)

		return videoMedia, cleanup, nil
	}

	stream, cleanup, err := downloader.FetchStreamFromURL(twitterMedia.MediaURLHTTPS)
	if err != nil {
		return nil, nil, err
	}

	return &gotgbot.InputMediaPhoto{Media: downloader.InputFileFromReader(filename, stream), ShowCaptionAboveMedia: showCaptionAbove}, cleanup, nil
}

func (h *Handler) getGuestToken() string {
	if token, found, err := cache.Lookup("twitter_guest_token"); err == nil && found && token != "" {
		return token
	}

	type guestToken struct {
		GuestToken string `json:"guest_token"`
	}
	var res guestToken

	retryCaller := downloader.LongRetryCaller()

	response, err := retryCaller.Request(guestTokenURL, httpclient.RequestParams{
		Method:    "POST",
		Headers:   defaultHeaders,
		Redirects: 3,
	})
	if err != nil {
		slog.Error("Failed to get guest token",
			"Post Info", []string{h.username, h.postID},
			"Error", err.Error())
		return ""
	}
	defer response.Body.Close()

	err = json.NewDecoder(response.Body).Decode(&res)
	if err != nil {
		slog.Error("Failed to unmarshal guest token",
			"Post Info", []string{h.username, h.postID},
			"Error", err.Error())
		return ""
	}

	if err := cache.SetCache("twitter_guest_token", res.GuestToken, 3*time.Hour); err != nil {
		slog.Warn("Failed to cache guest token", "Error", err.Error())
	}
	return res.GuestToken
}

func tweetUnavailableReason(res Result) string {
	if res.Reason != nil {
		switch *res.Reason {
		case "NsfwLoggedOut", "NsfwViewerHasNoStatedAge", "NsfwViewerIsUnderage":
			return "age-restricted"
		case "Protected":
			return "private"
		case "Deleted":
			return "deleted"
		}
	}
	if res.Typename == "TweetTombstone" || res.Typename == "TweetUnavailable" {
		return "unavailable"
	}
	return ""
}

func (h *Handler) getTwitterData() (*TwitterAPIData, string) {
	guestToken := h.getGuestToken()
	if guestToken == "" {
		return nil, ""
	}

	headers := make(map[string]string, len(defaultHeaders)+2)
	for key, value := range defaultHeaders {
		headers[key] = value
	}
	headers["x-guest-token"] = guestToken
	headers["cookie"] = fmt.Sprintf("guest_id=v1:%v;", guestToken)

	variables := map[string]any{
		"tweetId":                h.postID,
		"includePromotedContent": false,
		"withCommunity":          false,
		"withVoice":              false,
	}

	features := map[string]any{
		"creator_subscriptions_tweet_preview_api_enabled":                         true,
		"c9s_tweet_anatomy_moderator_badge_enabled":                               true,
		"tweetypie_unmention_optimization_enabled":                                true,
		"responsive_web_edit_tweet_api_enabled":                                   true,
		"graphql_is_translatable_rweb_tweet_is_translatable_enabled":              true,
		"view_counts_everywhere_api_enabled":                                      true,
		"longform_notetweets_consumption_enabled":                                 true,
		"responsive_web_twitter_article_tweet_consumption_enabled":                false,
		"tweet_awards_web_tipping_enabled":                                        false,
		"responsive_web_home_pinned_timelines_enabled":                            true,
		"freedom_of_speech_not_reach_fetch_enabled":                               true,
		"standardized_nudges_misinfo":                                             true,
		"tweet_with_visibility_results_prefer_gql_limited_actions_policy_enabled": true,
		"longform_notetweets_rich_text_read_enabled":                              true,
		"longform_notetweets_inline_media_enabled":                                true,
		"responsive_web_graphql_exclude_directive_enabled":                        true,
		"verified_phone_label_enabled":                                            false,
		"responsive_web_media_download_video_enabled":                             false,
		"responsive_web_graphql_skip_user_profile_image_extensions_enabled":       false,
		"responsive_web_graphql_timeline_navigation_enabled":                      true,
		"responsive_web_enhance_cards_enabled":                                    false,
	}

	fieldToggles := map[string]any{
		"withArticleRichContentState": true,
	}

	jsonMarshal := func(data any) []byte {
		result, _ := json.Marshal(data)
		return result
	}

	retryCaller := downloader.LongRetryCaller()

	response, err := retryCaller.Request(twitterAPIURL, httpclient.RequestParams{
		Method: "GET",
		Query: map[string]string{
			"variables":    string(jsonMarshal(variables)),
			"features":     string(jsonMarshal(features)),
			"fieldToggles": string(jsonMarshal(fieldToggles)),
		},
		Headers: headers,
	})

	if err != nil || response.Body == nil {
		return nil, ""
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, ""
	}
	var twitterAPIData TwitterAPIData
	if err := json.NewDecoder(response.Body).Decode(&twitterAPIData); err != nil || twitterAPIData == nil || twitterAPIData.Data.TweetResult == nil {
		return nil, ""
	}
	result := twitterAPIData.Data.TweetResult
	if reason := tweetUnavailableReason(result.Result); reason != "" {
		return nil, reason
	}
	if result.Legacy == nil || result.Core.UserResults.Result.Legacy == nil {
		return nil, ""
	}

	return &twitterAPIData, ""
}

func (h *Handler) getFxTwitterData() *FxTwitterAPIData {
	response, err := httpclient.Request(fxTwitterAPIURL+h.postID, httpclient.RequestParams{Method: http.MethodGet, Headers: embedAPIHeaders})
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusNotFound && response.StatusCode != http.StatusForbidden {
		return nil
	}
	var thread struct {
		Code   int            `json:"code"`
		Status FxTwitterTweet `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&thread); err != nil || thread.Status.ID != h.postID {
		return nil
	}
	tweet := thread.Status
	if tweet.Type != "tombstone" && (response.StatusCode != http.StatusOK || thread.Code != http.StatusOK || tweet.Type != "status" || tweet.Author.ScreenName == "") {
		return nil
	}
	if tweet.Quote != nil && tweet.Quote.Type == "tombstone" {
		tweet.Quote = nil
	}
	return &FxTwitterAPIData{Code: thread.Code, Tweet: tweet}
}

func (h *Handler) getVxTwitterData() *FxTwitterAPIData {
	retryCaller := downloader.LongRetryCaller()

	response, err := retryCaller.Request(vxTwitterAPIURL+h.postID, httpclient.RequestParams{
		Method:  "GET",
		Headers: embedAPIHeaders,
	})
	if err != nil || response.Body == nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}

	var vxTwitterData VxTwitterTweet
	if err := json.NewDecoder(response.Body).Decode(&vxTwitterData); err != nil || vxTwitterData.TweetID != h.postID {
		return nil
	}

	return &FxTwitterAPIData{Code: 200, Tweet: vxTwitterData.toFxTwitterTweet()}
}

func (t VxTwitterTweet) toFxTwitterTweet() FxTwitterTweet {
	tweet := FxTwitterTweet{
		Text:   t.Text,
		Author: FxTwitterAuthor{Name: t.UserName, ScreenName: t.UserScreenName},
	}

	if len(t.MediaExtended) > 0 {
		medias := make([]FxTwitterMedia, 0, len(t.MediaExtended))
		for _, m := range t.MediaExtended {
			mediaType := "photo"
			if m.Type == "video" || m.Type == "gif" {
				mediaType = "video"
			}
			medias = append(medias, FxTwitterMedia{
				URL:          m.URL,
				ThumbnailURL: m.ThumbnailURL,
				Width:        m.Size.Width,
				Height:       m.Size.Height,
				Type:         mediaType,
			})
		}
		tweet.Media = &FxTwitterMediaList{All: medias}
	}

	if t.QRT != nil && t.QRT.TweetID != "" {
		quote := t.QRT.toFxTwitterTweet()
		tweet.Quote = &quote
	}

	return tweet
}

func (h *Handler) collectFxMedia(items []FxTwitterMedia, policy downloader.CollectionPolicy) downloader.MediaCollection {
	results := downloader.DownloadAllMedia(items, func(index int, item FxTwitterMedia) (gotgbot.InputMedia, func(), error) {
		return h.downloadFxMedia(item, index)
	})
	collection := downloader.CollectMediaResults(results, policy)
	for _, failure := range collection.Failures {
		slog.Info("Failed to download tweet media", "Post", h.postID, "Index", failure.Index, "Error", failure.Err)
	}
	return collection
}

func (h *Handler) processFxTwitterAPI(twitterData *FxTwitterAPIData) (downloader.PostInfo, func()) {
	var main, quote downloader.MediaCollection
	var resources downloader.CleanupGroup
	if media := twitterData.Tweet.Media; media != nil && len(media.All) > 0 {
		main = h.collectFxMedia(media.All, downloader.AllowPartialUnlessSizeOrDisk)
		resources.Add(main.Cleanup)
		if failure, failed := h.collectionFailure(main); failed {
			resources.Close()
			return failure, nil
		}
	}
	if q := twitterData.Tweet.Quote; q != nil && q.Media != nil && len(q.Media.All) > 0 {
		quote = h.collectFxMedia(q.Media.All, downloader.AllowPartial)
		resources.Add(quote.Cleanup)
		if errors.Is(quote.Err, context.Canceled) {
			resources.Close()
			return downloader.NewErrorPostInfo(h.postID, quote.Err), nil
		}
	}
	allMedia, quoteMedia := main.Medias, quote.Medias
	if len(allMedia) == 0 && len(quoteMedia) == 0 {
		if err := errors.Join(main.FailureError(), quote.FailureError()); err != nil {
			return downloader.NewErrorPostInfo(h.postID, err), resources.Close
		}
		slog.Debug("No media found in tweet (fxTwitter)",
			"Post ID", h.postID)
		return downloader.NewNoMediaPostInfo(h.postID), resources.Close
	}

	var article *downloader.ArticleContent
	if twitterData.Tweet.Quote != nil {
		article = buildFxReplyArticle(twitterData.Tweet, allMedia, twitterData.Tweet.Quote, quoteMedia)
	}

	medias := allMedia
	if len(medias) == 0 {
		medias = quoteMedia
	}

	return downloader.NewMediaPostInfo(downloader.PostInfo{
		Medias:      medias,
		ID:          h.postID,
		Caption:     getFxTweetCaption(twitterData),
		InvertMedia: len(allMedia) == 0,
		Article:     article,
		Err:         errors.Join(main.FailureError(), quote.FailureError()),
	}, main.Incomplete || quote.Incomplete), resources.Close
}

func (h *Handler) downloadFxMedia(twitterMedia FxTwitterMedia, index int) (gotgbot.InputMedia, func(), error) {
	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Twitter_%s_%s_%d", h.username, h.postID, index))
	if len(twitterMedia.saveVariants) > 0 {
		return h.downloadSaveVideo(twitterMedia.saveVariants, filename)
	}
	if twitterMedia.Type == "video" {
		videoURL, err := h.selectVideoVariant(videoVariantRefsFromFx(twitterMedia))
		if err != nil {
			return nil, nil, err
		}

		stream, cleanup, err := downloader.FetchStreamFromURL(videoURL)
		if err != nil {
			return nil, nil, err
		}

		videoMedia := &gotgbot.InputMediaVideo{
			Media:                 downloader.InputFileFromReader(filename, stream),
			ShowCaptionAboveMedia: true,
			Width:                 int64(twitterMedia.Width),
			Height:                int64(twitterMedia.Height),
			SupportsStreaming:     true,
		}

		videoMedia.Thumbnail = h.downloadThumbnail(twitterMedia.ThumbnailURL, filename)

		return videoMedia, cleanup, nil
	}

	stream, cleanup, err := downloader.FetchStreamFromURL(twitterMedia.URL)
	if err != nil {
		return nil, nil, err
	}

	return &gotgbot.InputMediaPhoto{Media: downloader.InputFileFromReader(filename, stream), ShowCaptionAboveMedia: true}, cleanup, nil
}

func (h *Handler) downloadThumbnail(thumbnailURL, filename string) gotgbot.InputFile {
	if thumbnailURL == "" {
		return nil
	}
	thumbnail, err := downloader.FetchThumbnail(lifecycle.ShutdownContext(), thumbnailURL, downloader.ThumbnailOptions{Filename: filename})
	if err != nil {
		slog.Info("Failed to prepare thumbnail",
			"Post Info", []string{h.username, h.postID},
			"Error", err.Error())
	}
	return thumbnail
}

func buildFxReplyArticle(tweet FxTwitterTweet, mainMedias []gotgbot.InputMedia, quote *FxTwitterTweet, quoteMedias []gotgbot.InputMedia) *downloader.ArticleContent {
	var htmlBuilder strings.Builder
	var mediaList []gotgbot.InputRichMessageMedia

	writeFxTweetHeaderAndText(&htmlBuilder, tweet)

	if len(mainMedias) > 0 {
		mediaList = downloader.AppendRichMedia(&htmlBuilder, mainMedias, 1)
	}

	if quote != nil {
		htmlBuilder.WriteString("<blockquote>\n")
		writeFxTweetHeaderAndText(&htmlBuilder, *quote)
		if len(quoteMedias) > 0 {
			mediaList = append(mediaList, downloader.AppendRichMedia(&htmlBuilder, quoteMedias, len(mediaList)+1)...)
		}
		htmlBuilder.WriteString("</blockquote>\n")
	}

	return &downloader.ArticleContent{HTML: htmlBuilder.String(), Media: mediaList}
}

func writeFxTweetHeaderAndText(sb *strings.Builder, tweet FxTwitterTweet) {
	fmt.Fprintf(sb, "<p><b><a href=\"https://x.com/%s\">%s</a> (<code>@%s</code>)</b></p>\n",
		tweet.Author.ScreenName,
		escapeText(tweet.Author.Name),
		escapeText(tweet.Author.ScreenName))
	downloader.AppendCaptionParagraph(sb, escapeText(tweet.Text))
}

func escapeText(text string) string {
	return html.EscapeString(html.UnescapeString(text))
}

func replaceExpandedURLs(text string, urls []struct {
	URL         string `json:"url"`
	ExpandedURL string `json:"expanded_url"`
},
) string {
	if len(urls) == 0 || text == "" {
		return text
	}

	replaced := text
	for _, u := range urls {
		if u.URL == "" || u.ExpandedURL == "" {
			continue
		}
		replaced = strings.ReplaceAll(replaced, u.URL, u.ExpandedURL)
	}
	return replaced
}

func trimTrailingTCo(text string) string {
	trimmed := strings.TrimRight(text, " \n\r\t")
	for strings.HasPrefix(trimmed, "https://t.co/") {
		if idx := strings.LastIndexAny(trimmed, " \n\r\t"); idx != -1 {
			trimmed = strings.TrimRight(trimmed[:idx], " \n\r\t")
			continue
		}
		return ""
	}

	if idx := strings.LastIndex(trimmed, "https://t.co/"); idx != -1 {
		suffix := trimmed[idx:]
		if !strings.ContainsAny(suffix, " \n\r\t") {
			if idx > 0 {
				trimmed = strings.TrimRight(trimmed[:idx], " \n\r\t")
			} else {
				trimmed = ""
			}
		}
	}

	return trimmed
}

func cleanText(text string, legacy Legacy) string {
	expanded := replaceExpandedURLs(text, legacy.Entities.Urls)
	return trimTrailingTCo(expanded)
}

func getTweetCaption(twitterData *TwitterAPIData) string {
	const maxQuotedTextRunes = 248

	tweet := (*twitterData).Data.TweetResult.Result
	if tweet.Legacy == nil {
		return ""
	}

	var caption strings.Builder

	tweetText := tweet.Legacy.FullText
	quotedStatusResult := (*twitterData).Data.TweetResult.QuotedStatusResult

	if tweet.NoteTweet != nil && quotedStatusResult == nil {
		tweetText = tweet.NoteTweet.NoteTweetResults.Result.Text
	}

	fmt.Fprintf(&caption, "<b><a href=\"https://x.com/%s\">%s</a> (<code>@%s</code>)</b>:\n%s",
		tweet.Core.UserResults.Result.Legacy.ScreenName,
		escapeText(tweet.Core.UserResults.Result.Legacy.Name),
		escapeText(tweet.Core.UserResults.Result.Legacy.ScreenName),
		escapeText(cleanText(tweetText, tweet.Legacy)))

	if quotedStatusResult != nil && quotedStatusResult.Legacy != nil && quotedStatusResult.Core.UserResults.Result.Legacy != nil {
		quotedText := cleanText(quotedStatusResult.Legacy.FullText, quotedStatusResult.Legacy)
		if utf8.RuneCountInString(quotedText) > maxQuotedTextRunes {
			runes := []rune(quotedText)
			quotedText = string(runes[:maxQuotedTextRunes]) + "\n..."
		}

		fmt.Fprintf(&caption, "\n<blockquote><i>Quoting</i> <b><a href=\"https://x.com/%s\">%s</a> (<code>@%s</code>)</b>:\n%s</blockquote>",
			quotedStatusResult.Core.UserResults.Result.Legacy.ScreenName,
			escapeText(quotedStatusResult.Core.UserResults.Result.Legacy.Name),
			escapeText(quotedStatusResult.Core.UserResults.Result.Legacy.ScreenName),
			escapeText(quotedText))
	}

	return caption.String()
}

func getFxTweetCaption(twitterData *FxTwitterAPIData) string {
	const maxQuotedTextRunes = 248

	if twitterData.Tweet.Author.ScreenName == "" {
		return escapeText(twitterData.Tweet.Text)
	}
	var caption strings.Builder

	fmt.Fprintf(&caption, "<b><a href=\"https://x.com/%s\">%s</a> (<code>@%s</code>)</b>:\n%s",
		twitterData.Tweet.Author.ScreenName,
		escapeText(twitterData.Tweet.Author.Name),
		escapeText(twitterData.Tweet.Author.ScreenName),
		escapeText(twitterData.Tweet.Text))

	if twitterData.Tweet.Quote != nil {
		quotedText := twitterData.Tweet.Quote.Text
		if utf8.RuneCountInString(quotedText) > maxQuotedTextRunes {
			runes := []rune(quotedText)
			quotedText = string(runes[:maxQuotedTextRunes]) + "\n..."
		}

		fmt.Fprintf(&caption, "\n<blockquote><i>Quoting</i> <b><a href=\"https://x.com/%s\">%s</a> (<code>@%s</code>)</b>:\n%s</blockquote>",
			twitterData.Tweet.Quote.Author.ScreenName,
			escapeText(twitterData.Tweet.Quote.Author.Name),
			escapeText(twitterData.Tweet.Quote.Author.ScreenName),
			escapeText(quotedText))
	}

	return caption.String()
}
