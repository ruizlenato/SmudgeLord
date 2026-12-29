// Package twitter implements a Twitter/X media downloader.
package twitter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/database/cache"
	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/images"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	twitterAPIURL   = "https://twitter.com/i/api/graphql/2ICDjqPd81tulZcYrtpTuQ/TweetResultByRestId"
	guestTokenURL   = "https://api.twitter.com/1.1/guest/activate.json"
	fxTwitterAPIURL = "https://api.fxtwitter.com/status/"
	vxTwitterAPIURL = "https://api.vxtwitter.com/status/"
)

var (
	defaultHeaders = map[string]string{
		"Authorization":             "Bearer AAAAAAAAAAAAAAAAAAAAANRILgAAAAAAnNwIzUejRCOuH5E6I8xnZz4puTs%3D1Zv7ttfk8LF81IUq16cHjhLTvJu4FA33AGWWjCpTnA",
		"x-twitter-client-language": "en",
		"x-twitter-active-user":     "yes",
		"content-type":              "application/json",
	}

	postIDRegex = regexp.MustCompile(`.*(?:twitter|x).com/.+status/([A-Za-z0-9]+)`)
)

func Handle(text string, opts downloader.Options) downloader.PostInfo {
	handler := &Handler{forceSmallVideos: opts.ForceSmallVideos, forceBigVideos: opts.ForceBigVideos}
	if !handler.setPostID(text) {
		return downloader.PostInfo{}
	}

	if postInfo, err := downloader.GetMediaCache(handler.postID); err == nil {
		return postInfo
	}

	twitterData, unavailableReason := handler.getTwitterData()
	if twitterData == nil {
		fxTwitterData := handler.getFxTwitterData()
		if fxTwitterData != nil {
			postInfo, cleanup := handler.processFxTwitterAPI(fxTwitterData)
			postInfo.Cleanup = downloader.CombineCleanups(postInfo.Cleanup, cleanup)
			return postInfo
		}
		if vxTwitterData := handler.getVxTwitterData(); vxTwitterData != nil {
			handler.username = vxTwitterData.Tweet.Author.ScreenName
			postInfo, cleanup := handler.processFxTwitterAPI(vxTwitterData)
			postInfo.Cleanup = downloader.CombineCleanups(postInfo.Cleanup, cleanup)
			return postInfo
		}
		if unavailableReason != "" {
			slog.Info("Twitter post unavailable", "Post ID", handler.postID, "Reason", unavailableReason)
			return downloader.NewUnavailablePostInfoWithReason(handler.postID, unavailableReason)
		}
		return downloader.NewUnavailablePostInfo(handler.postID)
	}

	handler.username = (*twitterData).Data.TweetResult.Core.UserResults.Result.Legacy.ScreenName
	postInfo, cleanup := handler.processTwitterAPI(twitterData)
	postInfo.Cleanup = downloader.CombineCleanups(postInfo.Cleanup, cleanup)
	return postInfo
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

func collectResultCleanups(results []downloader.MediaResult) []func() {
	cleanups := make([]func(), 0, len(results))
	for _, result := range results {
		if result.Cleanup != nil {
			cleanups = append(cleanups, result.Cleanup)
		}
	}
	return cleanups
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

	mediaItems := make([]gotgbot.InputMedia, mediaCount)
	results := downloader.DownloadAllMedia(allTweetMedia, func(_ int, twitterMedia Media) (gotgbot.InputMedia, func(), error) {
		if twitterMedia.ExtMediaAvailability.Status != "" && twitterMedia.ExtMediaAvailability.Status != "Available" {
			return nil, nil, &MediaUnavailableError{
				Status: twitterMedia.ExtMediaAvailability.Status,
				Reason: twitterMedia.ExtMediaAvailability.Reason,
			}
		}
		return h.downloadMedia(twitterMedia, true)
	})

	cleanups := collectResultCleanups(results)

	var unavailableReason string
	incomplete := false
	for _, result := range results {
		if result.Err != nil {
			if sizeErr, ok := errors.AsType[*downloader.FileTooLargeError](result.Err); ok {
				return fileTooLargePostInfo(h.postID, sizeErr), downloader.CombineCleanups(cleanups...)
			}
			if _, ok := errors.AsType[*downloader.DiskSpaceError](result.Err); ok {
				return downloader.NewUnavailablePostInfoWithReason(h.postID, "disk-space"), downloader.CombineCleanups(cleanups...)
			}
			incomplete = true
			if unavailableErr, ok := errors.AsType[*MediaUnavailableError](result.Err); ok {
				slog.Info("Media unavailable in carousel", "Post Info", []string{h.username, h.postID},
					"Media Count", result.Index, "Error", unavailableErr.Error())
				if unavailableReason == "" {
					unavailableReason = unavailableErr.Reason
				}
			} else {
				slog.Error("Failed to download media in carousel", "Post Info", []string{h.username, h.postID},
					"Media Count", result.Index, "Error", result.Err.Error())
			}
			continue
		}
		if result.Media != nil {
			mediaItems[result.Index] = result.Media
		}
	}

	nonNil := make([]gotgbot.InputMedia, 0, len(mediaItems))
	for _, m := range mediaItems {
		if m != nil {
			nonNil = append(nonNil, m)
		}
	}

	if len(nonNil) == 0 {
		if unavailableReason != "" {
			return downloader.NewUnavailablePostInfoWithReason(h.postID, unavailableReason), downloader.CombineCleanups(cleanups...)
		}
		return downloader.NewUnavailablePostInfo(h.postID), downloader.CombineCleanups(cleanups...)
	}

	article, articleCleanups, articleIncomplete := h.tryBuildReplyArticle(twitterData, nonNil)
	if len(articleCleanups) > 0 {
		cleanups = append(cleanups, articleCleanups...)
	}

	return downloader.PostInfo{
		Medias:      nonNil,
		ID:          h.postID,
		Caption:     getTweetCaption(twitterData),
		InvertMedia: invertMedia,
		Article:     article,
		Incomplete:  incomplete || articleIncomplete,
	}, downloader.CombineCleanups(cleanups...)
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
	var medias []gotgbot.InputMedia
	var cleanups []func()
	incomplete := false
	for _, res := range results {
		if res.Err != nil {
			incomplete = true
			slog.Info("Failed to download referenced tweet media",
				"Post Info", []string{h.username, h.postID},
				"Media Count", res.Index, "Error", res.Err.Error())
			continue
		}
		if res.Cleanup != nil {
			cleanups = append(cleanups, res.Cleanup)
		}
		if res.Media != nil {
			medias = append(medias, res.Media)
		}
	}
	return medias, cleanups, incomplete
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

	if quoted := tweet.QuotedStatusResult; quoted != nil && quoted.Result.Legacy != nil && quoted.Result.Core.UserResults.Result.Legacy != nil {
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

func fileTooLargePostInfo(postID string, err *downloader.FileTooLargeError) downloader.PostInfo {
	if err.AlternativeSize > 0 {
		return downloader.NewFileTooLargePostInfoWithAlternative(postID, err.Size, err.AlternativeSize)
	}
	return downloader.NewFileTooLargePostInfo(postID)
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

		if twitterMedia.MediaURLHTTPS != "" {
			thumbnail, thumbErr := downloader.FetchBytesFromURL(twitterMedia.MediaURLHTTPS)
			if thumbErr != nil {
				cleanup()
				return nil, nil, thumbErr
			}
			if resized, err := images.ResizeThumbnail(thumbnail); err == nil {
				videoMedia.Thumbnail = downloader.InputFileFromReader(filename, bytes.NewReader(resized))
			} else {
				slog.Error("Failed to resize thumbnail",
					"Post Info", []string{h.username, h.postID},
					"Error", err.Error())
			}
		}

		return videoMedia, cleanup, nil
	}

	stream, cleanup, err := downloader.FetchStreamFromURL(twitterMedia.MediaURLHTTPS)
	if err != nil {
		return nil, nil, err
	}

	return &gotgbot.InputMediaPhoto{Media: downloader.InputFileFromReader(filename, stream), ShowCaptionAboveMedia: showCaptionAbove}, cleanup, nil
}

func (h *Handler) getGuestToken() string {
	if token, err := cache.GetCache("twitter_guest_token"); token != "" && err == nil {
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

	cache.SetCache("twitter_guest_token", res.GuestToken, 3*time.Hour)
	return res.GuestToken
}

func isAgeRestrictedResult(res Result) bool {
	if res.Typename == "TweetTombstone" {
		return true
	}
	if res.Reason == nil {
		return false
	}
	switch *res.Reason {
	case "NsfwLoggedOut", "NsfwViewerHasNoStatedAge", "NsfwViewerIsUnderage":
		return true
	}
	return false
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

	var twitterAPIData *TwitterAPIData
	err = json.NewDecoder(response.Body).Decode(&twitterAPIData)
	if err != nil {
		return nil, ""
	}

	if twitterAPIData != nil &&
		(*twitterAPIData).Data.TweetResult != nil &&
		isAgeRestrictedResult((*twitterAPIData).Data.TweetResult.Result) {
		return nil, "age-restricted"
	}

	if twitterAPIData == nil ||
		(*twitterAPIData).Data.TweetResult == nil ||
		(*twitterAPIData).Data.TweetResult.Legacy == nil {
		return nil, ""
	}

	return twitterAPIData, ""
}

func (h *Handler) getFxTwitterData() *FxTwitterAPIData {
	retryCaller := downloader.LongRetryCaller()

	response, err := retryCaller.Request(fxTwitterAPIURL+h.postID, httpclient.RequestParams{
		Method:  "GET",
		Headers: downloader.GenericHeaders,
	})
	if err != nil || response.Body == nil {
		return nil
	}
	defer response.Body.Close()

	var fxTwitterAPIData *FxTwitterAPIData
	err = json.NewDecoder(response.Body).Decode(&fxTwitterAPIData)
	if err != nil {
		return nil
	}

	if fxTwitterAPIData == nil || fxTwitterAPIData.Code != 200 {
		return nil
	}

	return fxTwitterAPIData
}

func (h *Handler) getVxTwitterData() *FxTwitterAPIData {
	retryCaller := downloader.LongRetryCaller()

	response, err := retryCaller.Request(vxTwitterAPIURL+h.postID, httpclient.RequestParams{
		Method:  "GET",
		Headers: downloader.GenericHeaders,
	})
	if err != nil || response.Body == nil {
		return nil
	}
	defer response.Body.Close()

	var vxTwitterData VxTwitterTweet
	if err := json.NewDecoder(response.Body).Decode(&vxTwitterData); err != nil || vxTwitterData.TweetID == "" {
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
		tweet.Media = &struct {
			All []FxTwitterMedia `json:"all"`
		}{All: medias}
	}

	if t.QRT != nil && t.QRT.TweetID != "" {
		quote := t.QRT.toFxTwitterTweet()
		tweet.Quote = &quote
	}

	return tweet
}

func (h *Handler) processFxTwitterAPI(twitterData *FxTwitterAPIData) (downloader.PostInfo, func()) {
	var (
		allMedia          []gotgbot.InputMedia
		quoteMedia        []gotgbot.InputMedia
		cleanups          []func()
		quoteMediaPresent bool
		incomplete        bool
	)

	if twitterData.Tweet.Media != nil && len(twitterData.Tweet.Media.All) > 0 {
		results := downloader.DownloadAllMedia(twitterData.Tweet.Media.All, func(index int, twitterMedia FxTwitterMedia) (gotgbot.InputMedia, func(), error) {
			return h.downloadFxMedia(twitterMedia, index)
		})
		cleanups = append(cleanups, collectResultCleanups(results)...)
		var mediaItems []gotgbot.InputMedia
		for _, result := range results {
			if result.Err != nil {
				if sizeErr, ok := errors.AsType[*downloader.FileTooLargeError](result.Err); ok {
					return fileTooLargePostInfo(h.postID, sizeErr), downloader.CombineCleanups(cleanups...)
				}
				if _, ok := errors.AsType[*downloader.DiskSpaceError](result.Err); ok {
					return downloader.NewUnavailablePostInfoWithReason(h.postID, "disk-space"), downloader.CombineCleanups(cleanups...)
				}
				incomplete = true
				slog.Error("Failed to download media in carousel",
					"Post Info", []string{h.username, h.postID},
					"Media Count", result.Index, "Error", result.Err.Error())
				continue
			}
			if result.Media != nil {
				mediaItems = append(mediaItems, result.Media)
			}
		}
		allMedia = mediaItems
	}

	if twitterData.Tweet.Quote != nil && twitterData.Tweet.Quote.Media != nil && len(twitterData.Tweet.Quote.Media.All) > 0 {
		quoteMediaPresent = true
		results := downloader.DownloadAllMedia(twitterData.Tweet.Quote.Media.All, func(index int, twitterMedia FxTwitterMedia) (gotgbot.InputMedia, func(), error) {
			return h.downloadFxMedia(twitterMedia, index)
		})
		cleanups = append(cleanups, collectResultCleanups(results)...)
		var mediaItems []gotgbot.InputMedia
		for _, result := range results {
			if result.Err != nil {
				if sizeErr, ok := errors.AsType[*downloader.FileTooLargeError](result.Err); ok {
					return fileTooLargePostInfo(h.postID, sizeErr), downloader.CombineCleanups(cleanups...)
				}
				if _, ok := errors.AsType[*downloader.DiskSpaceError](result.Err); ok {
					return downloader.NewUnavailablePostInfoWithReason(h.postID, "disk-space"), downloader.CombineCleanups(cleanups...)
				}
				incomplete = true
				slog.Error("Failed to download media in carousel",
					"Post Info", []string{h.username, h.postID},
					"Media Count", result.Index, "Error", result.Err.Error())
				continue
			}
			if result.Media != nil {
				mediaItems = append(mediaItems, result.Media)
			}
		}
		quoteMedia = mediaItems
	}

	if len(allMedia) == 0 && len(quoteMedia) == 0 {
		slog.Debug("No media found in tweet (fxTwitter)",
			"Post ID", h.postID)
		return downloader.NewNoMediaPostInfo(h.postID), downloader.CombineCleanups(cleanups...)
	}

	var article *downloader.ArticleContent
	if twitterData.Tweet.Quote != nil {
		article = buildFxReplyArticle(twitterData.Tweet, allMedia, twitterData.Tweet.Quote, quoteMedia)
	}

	medias := allMedia
	if len(medias) == 0 {
		medias = quoteMedia
	}

	return downloader.PostInfo{
		Medias:      medias,
		ID:          h.postID,
		Caption:     getFxTweetCaption(twitterData),
		InvertMedia: quoteMediaPresent && len(allMedia) == 0,
		Article:     article,
		Incomplete:  incomplete,
	}, downloader.CombineCleanups(cleanups...)
}

func (h *Handler) downloadFxMedia(twitterMedia FxTwitterMedia, index int) (gotgbot.InputMedia, func(), error) {
	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Twitter_%s_%s_%d", h.username, h.postID, index))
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

		if twitterMedia.ThumbnailURL != "" {
			thumbnail, thumbErr := downloader.FetchBytesFromURL(twitterMedia.ThumbnailURL)
			if thumbErr != nil {
				cleanup()
				return nil, nil, thumbErr
			}
			if resized, err := images.ResizeThumbnail(thumbnail); err == nil {
				videoMedia.Thumbnail = downloader.InputFileFromReader(filename, bytes.NewReader(resized))
			} else {
				slog.Error("Failed to resize thumbnail",
					"Post Info", []string{h.username, h.postID},
					"Error", err.Error())
			}
		}

		return videoMedia, cleanup, nil
	}

	stream, cleanup, err := downloader.FetchStreamFromURL(twitterMedia.URL)
	if err != nil {
		return nil, nil, err
	}

	return &gotgbot.InputMediaPhoto{Media: downloader.InputFileFromReader(filename, stream), ShowCaptionAboveMedia: true}, cleanup, nil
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
}) string {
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
