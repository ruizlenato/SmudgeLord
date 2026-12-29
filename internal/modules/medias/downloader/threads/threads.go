// Package threads implements a Threads media downloader.
package threads

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"regexp"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/instagram"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

func Handle(text string, _ downloader.Options) downloader.PostInfo {
	handler := &Handler{}
	if !handler.setPostID(text) {
		return downloader.PostInfo{}
	}

	if postInfo, err := downloader.GetMediaCache(handler.postID); err == nil {
		return postInfo
	}

	graphQLData := handler.getThreadsData()
	if graphQLData == nil {
		return downloader.PostInfo{}
	}
	if len(graphQLData.Data.Data.Edges) == 0 || len(graphQLData.Data.Data.Edges[0].Node.ThreadItems) == 0 {
		return downloader.NewUnavailablePostInfo(handler.postID)
	}

	post := graphQLData.Data.Data.Edges[0].Node.ThreadItems[0].Post
	if strings.HasPrefix(post.TextPostAppInfo.LinkPreviewAttachment.DisplayURL, "instagram.com") {
		return instagram.Handle(post.TextPostAppInfo.LinkPreviewAttachment.URL, downloader.Options{})
	}
	handler.username = post.User.Username

	medias, cleanup := handler.processMedia(graphQLData)

	postInfo := downloader.PostInfo{
		ID:      handler.postID,
		Medias:  medias,
		Caption: getCaption(graphQLData),
		Cleanup: cleanup,
	}

	if post.TextPostAppInfo.ShareInfo != nil && post.TextPostAppInfo.ShareInfo.QuotedPost != nil {
		article, articleCleanup := handler.buildArticle(graphQLData, postInfo.Medias)
		if article != nil {
			postInfo.Article = article
			postInfo.Cleanup = downloader.CombineCleanups(postInfo.Cleanup, articleCleanup)
		}
	}

	if len(postInfo.Medias) == 0 && postInfo.Article == nil {
		if postInfo.Cleanup != nil {
			postInfo.Cleanup()
		}
		return downloader.NewNoMediaPostInfo(handler.postID)
	}

	return postInfo
}

const threadsShortcodeAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

var (
	threadsShortcodeRegex = regexp.MustCompile(`threads\.(?:net|com)/(?:@[^/]+/post|t)/([A-Za-z0-9_-]+)`)
	threadsPostIDRegex    = regexp.MustCompile(`"post_id"\s*:\s*"(\d+)"`)
)

func decodeThreadsShortcode(code string) string {
	if code == "" {
		return ""
	}
	n := new(big.Int)
	base64Int := big.NewInt(64)
	for i := 0; i < len(code); i++ {
		idx := strings.IndexByte(threadsShortcodeAlphabet, code[i])
		if idx < 0 {
			return ""
		}
		n.Mul(n, base64Int)
		n.Add(n, big.NewInt(int64(idx)))
	}
	if n.Sign() <= 0 {
		return ""
	}
	return n.String()
}

func extractThreadsPostIDFromHTML(body []byte) string {
	if matches := threadsPostIDRegex.FindSubmatch(body); len(matches) > 1 {
		return string(matches[1])
	}
	return ""
}

func (h *Handler) setPostID(postURL string) bool {
	h.postURL = postURL

	if matches := threadsShortcodeRegex.FindStringSubmatch(postURL); len(matches) > 1 {
		if decoded := decodeThreadsShortcode(matches[1]); decoded != "" {
			h.postID = decoded
			return true
		}
	}

	response, err := utils.Request(postURL, utils.RequestParams{
		Method: "GET",
		Headers: map[string]string{
			"User-Agent":                downloader.GenericHeaders["User-Agent"],
			"Accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
			"Sec-Fetch-Dest":            "document",
			"Sec-Fetch-Mode":            "navigate",
			"Sec-Fetch-Site":            "none",
			"Upgrade-Insecure-Requests": "1",
		},
	})
	if err != nil {
		return false
	}
	defer response.Body.Close()

	if response.Request != nil && response.Request.URL != nil && strings.Contains(response.Request.URL.RawQuery, "error=invalid_post") {
		return false
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		slog.Error("Failed to read response body",
			"Post Info", []string{h.username, h.postID},
			"Error", err.Error())
		return false
	}

	postID := extractThreadsPostIDFromHTML(body)
	if postID == "" {
		return false
	}
	h.postID = postID
	return true
}

func (h *Handler) getThreadsData() ThreadsData {
	const maxAttempts = 2

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		lsd := utils.RandomString(10)
		headers := downloader.CloneHeaders(downloader.GenericHeaders)
		headers["Content-Type"] = "application/x-www-form-urlencoded"
		headers["X-Fb-Lsd"] = lsd
		headers["X-Ig-App-Id"] = "238260118697367"
		headers["Sec-Fetch-Mode"] = "cors"
		headers["Sec-Fetch-Site"] = "same-origin"
		response, err := utils.Request("https://www.threads.com/api/graphql", utils.RequestParams{
			Method:  "POST",
			Headers: headers,
			BodyString: []string{
				fmt.Sprintf(`variables={
			"first":1,
			"postID":"%v",
			"__relay_internal__pv__BarcelonaIsLoggedInrelayprovider":false,
			"__relay_internal__pv__BarcelonaIsThreadContextHeaderEnabledrelayprovider":false,
			"__relay_internal__pv__BarcelonaIsThreadContextHeaderFollowButtonEnabledrelayprovider":false,
			"__relay_internal__pv__BarcelonaUseCometVideoPlaybackEnginerelayprovider":false,
			"__relay_internal__pv__BarcelonaOptionalCookiesEnabledrelayprovider":false,
			"__relay_internal__pv__BarcelonaIsViewCountEnabledrelayprovider":false,
			"__relay_internal__pv__BarcelonaShouldShowFediverseM075Featuresrelayprovider":false}`, h.postID),
				`doc_id=7448594591874178`,
				`lsd=` + lsd,
			},
		})
		if err != nil {
			continue
		}

		body, readErr := io.ReadAll(response.Body)
		statusCode := response.StatusCode
		response.Body.Close()
		if readErr != nil {
			continue
		}

		if statusCode != http.StatusOK || len(body) == 0 {
			if attempt < maxAttempts {
				continue
			}
			slog.Warn("Empty or non-200 Threads GQL response",
				"PostID", h.postID,
				"PostURL", h.postURL,
				"StatusCode", statusCode,
				"Bytes", len(body))
			return nil
		}

		var threadsData ThreadsData
		if err := json.Unmarshal(body, &threadsData); err != nil {
			if attempt < maxAttempts {
				continue
			}
			slog.Error("Failed to unmarshal Threads GQLData",
				"PostID", h.postID,
				"PostURL", h.postURL,
				"StatusCode", statusCode,
				"Error", err.Error())
			return nil
		}

		return threadsData
	}

	return nil
}

func (h *Handler) processMedia(data ThreadsData) ([]gotgbot.InputMedia, func()) {
	post := data.Data.Data.Edges[0].Node.ThreadItems[0].Post
	return h.processPostMedia(post)
}

func (h *Handler) processPostMedia(post Post) ([]gotgbot.InputMedia, func()) {
	switch {
	case post.CarouselMedia != nil:
		return h.handleCarousel(post)
	case len(post.VideoVersions) > 0:
		return h.handleVideo(post)
	case len(post.ImageVersions.Candidates) > 0:
		return h.handleImage(post)
	default:
		return nil, nil
	}
}

func getCaption(threadsData ThreadsData) string {
	username := html.EscapeString(threadsData.Data.Data.Edges[0].Node.ThreadItems[0].Post.User.Username)
	return fmt.Sprintf("<b><a href='https://www.threads.net/@%s'>%s</a>:</b>\n%s",
		username,
		username,
		html.EscapeString(threadsData.Data.Data.Edges[0].Node.ThreadItems[0].Post.Caption.Text))
}

func (h *Handler) buildArticle(data ThreadsData, mainMedias []gotgbot.InputMedia) (*downloader.ArticleContent, func()) {
	post := data.Data.Data.Edges[0].Node.ThreadItems[0].Post
	if post.TextPostAppInfo.ShareInfo == nil || post.TextPostAppInfo.ShareInfo.QuotedPost == nil {
		return nil, nil
	}

	quotedPost := *post.TextPostAppInfo.ShareInfo.QuotedPost

	var htmlBuilder strings.Builder
	var mediaList []gotgbot.InputRichMessageMedia

	writeThreadsHeaderAndText(&htmlBuilder, post.User.Username, post.Caption.Text)

	if len(mainMedias) > 0 {
		mediaList = downloader.AppendRichMedia(&htmlBuilder, mainMedias, 1)
	}

	htmlBuilder.WriteString("<blockquote>\n")

	writeThreadsHeaderAndText(&htmlBuilder, quotedPost.User.Username, quotedPost.Caption.Text)

	quoteMedias, quoteCleanup := h.processPostMedia(quotedPost)
	if len(quoteMedias) > 0 {
		mediaList = append(mediaList, downloader.AppendRichMedia(&htmlBuilder, quoteMedias, len(mediaList)+1)...)
	}

	htmlBuilder.WriteString("</blockquote>\n")

	if len(mediaList) == 0 {
		return nil, nil
	}

	return &downloader.ArticleContent{HTML: htmlBuilder.String(), Media: mediaList}, quoteCleanup
}

func writeThreadsHeaderAndText(sb *strings.Builder, username, text string) {
	username = html.EscapeString(username)
	fmt.Fprintf(sb, "<p><b><a href=\"https://www.threads.net/@%s\">%s</a></b></p>\n", username, username)
	downloader.AppendCaptionParagraph(sb, html.EscapeString(text))
}

func (h *Handler) handleCarousel(post Post) ([]gotgbot.InputMedia, func()) {
	mediaCount := len(*post.CarouselMedia)
	mediaItems := make([]gotgbot.InputMedia, mediaCount)

	results := downloader.DownloadAllMedia(*post.CarouselMedia, func(index int, threadsMedia CarouselMedia) (gotgbot.InputMedia, func(), error) {
		filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Threads_%d_%s_%s", index, h.username, h.postID))
		if len(threadsMedia.VideoVersions) == 0 {
			if len(threadsMedia.ImageVersions.Candidates) == 0 {
				return nil, nil, fmt.Errorf("no image candidates available")
			}
			stream, cleanup, err := downloader.FetchStreamFromURL(threadsMedia.ImageVersions.Candidates[0].URL)
			if err != nil {
				return nil, nil, err
			}
			return &gotgbot.InputMediaPhoto{Media: downloader.InputFileFromReader(filename, stream)}, cleanup, nil
		}

		stream, cleanup, err := downloader.FetchStreamFromURL(threadsMedia.VideoVersions[0].URL)
		if err != nil {
			return nil, nil, err
		}

		videoMedia := &gotgbot.InputMediaVideo{
			Media:             downloader.InputFileFromReader(filename, stream),
			Width:             int64(threadsMedia.OriginalWidth),
			Height:            int64(threadsMedia.OriginalHeight),
			SupportsStreaming: true,
		}
		if len(threadsMedia.ImageVersions.Candidates) > 0 {
			thumbnail, thumbErr := downloader.FetchBytesFromURL(threadsMedia.ImageVersions.Candidates[0].URL)
			if thumbErr != nil {
				if cleanup != nil {
					cleanup()
				}
				return nil, nil, thumbErr
			}
			if thumbnail != nil {
				if thumbnailBytes, resizeErr := utils.ResizeThumbnail(thumbnail); resizeErr != nil {
					slog.Info("Failed to resize thumbnail",
						"Post Info", []string{h.username, h.postID},
						"Error", resizeErr.Error())
				} else if len(thumbnailBytes) > 0 {
					videoMedia.Thumbnail = downloader.InputFileFromBytes(filename, thumbnailBytes)
				}
			}
		}

		return videoMedia, cleanup, nil
	})

	var cleanups []func()
	addCleanup := func(cleanup func()) {
		if cleanup != nil {
			cleanups = append(cleanups, cleanup)
		}
	}

	for _, result := range results {
		if result.Err != nil {
			slog.Error("Failed to download media in carousel",
				"Post Info", []string{h.username, h.postID},
				"Media Count", result.Index,
				"Error", result.Err.Error())
			continue
		}
		addCleanup(result.Cleanup)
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

	return nonNil, downloader.CombineCleanups(cleanups...)
}

func (h *Handler) handleVideo(post Post) ([]gotgbot.InputMedia, func()) {
	if len(post.VideoVersions) == 0 {
		return nil, nil
	}
	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Threads_%s_%s", h.username, h.postID))
	file, cleanup, err := downloader.FetchStreamFromURL(post.VideoVersions[0].URL)
	if err != nil {
		slog.Error("Failed to download video",
			"Post Info", []string{h.username, h.postID},
			"Error", err.Error())
		return nil, nil
	}

	videoMedia := &gotgbot.InputMediaVideo{
		Media:             downloader.InputFileFromReader(filename, file),
		Width:             int64(post.OriginalWidth),
		Height:            int64(post.OriginalHeight),
		SupportsStreaming: true,
	}

	if len(post.ImageVersions.Candidates) > 0 {
		thumbnail, err := downloader.FetchBytesFromURL(post.ImageVersions.Candidates[0].URL)
		if err != nil {
			if cleanup != nil {
				cleanup()
			}
			slog.Error("Failed to download thumbnail",
				"Post Info", []string{h.username, h.postID},
				"Error", err.Error())
			return nil, nil
		}

		resized, err := utils.ResizeThumbnail(thumbnail)
		if err != nil {
			slog.Info("Failed to resize thumbnail",
				"Post Info", []string{h.username, h.postID},
				"Error", err.Error())
		} else if len(resized) > 0 {
			videoMedia.Thumbnail = downloader.InputFileFromBytes(filename, resized)
		}
	}

	return []gotgbot.InputMedia{videoMedia}, cleanup
}

func (h *Handler) handleImage(post Post) ([]gotgbot.InputMedia, func()) {
	if len(post.ImageVersions.Candidates) == 0 {
		return nil, nil
	}
	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Threads_%s_%s", h.username, h.postID))
	file, cleanup, err := downloader.FetchStreamFromURL(post.ImageVersions.Candidates[0].URL)
	if err != nil {
		slog.Error("Failed to download image",
			"Post Info", []string{h.username, h.postID},
			"Error", err.Error())
		return nil, nil
	}

	return []gotgbot.InputMedia{&gotgbot.InputMediaPhoto{
		Media: downloader.InputFileFromReader(filename, file),
	}}, cleanup
}
