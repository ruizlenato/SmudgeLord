// Package pinterest implements a Pinterest media downloader.
package pinterest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	pinFetchAttempts = 4
	pinFetchDelay    = 300 * time.Millisecond
)

func Handle(text string, _ downloader.Options) downloader.PostInfo {
	handler := &Handler{}
	if !handler.setPostID(text) {
		return downloader.PostInfo{}
	}

	key := downloader.NewMediaCacheKey(downloader.CachePinterest, handler.postID)
	if postInfo, found, err := downloader.GetMediaCache(key); err == nil && found {
		return postInfo
	}

	medias, caption, cleanup, err := handler.processMedia()
	if err != nil {
		post := downloader.NewErrorPostInfo(handler.postID, err)
		post.Cleanup = cleanup
		return post
	}
	if len(medias) == 0 && !handler.incomplete {
		return downloader.PostInfo{ID: handler.postID, Status: downloader.PostNoMedia, Cleanup: cleanup}
	}

	return key.Bind(downloader.NewMediaPostInfo(downloader.PostInfo{
		ID:      handler.postID,
		Medias:  medias,
		Caption: caption,
		Cleanup: cleanup,
	}, handler.incomplete))
}

func (h *Handler) setPostID(url string) bool {
	if matches := pinURLRegex.FindStringSubmatch(url); len(matches) > 1 {
		h.postID = matches[1]
		return true
	}

	if matches := shortLinkRegex.FindStringSubmatch(url); len(matches) > 1 {
		resolvedID := h.resolveShortLink(matches[1])
		if resolvedID != "" {
			h.postID = resolvedID
			return true
		}
	}

	retryCaller := downloader.DefaultRetryCaller()

	response, err := retryCaller.Request(url, httpclient.RequestParams{
		Method:    "GET",
		Redirects: 4,
	})
	if err != nil {
		return false
	}
	defer response.Body.Close()

	finalURL := response.Request.URL.String()
	if matches := pinURLRegex.FindStringSubmatch(finalURL); len(matches) > 1 {
		h.postID = matches[1]
		return true
	}

	return false
}

func (h *Handler) resolveShortLink(shortID string) string {
	retryCaller := downloader.DefaultRetryCaller()

	response, err := retryCaller.Request(
		fmt.Sprintf("https://api.pinterest.com/url_shortener/%s/redirect/", shortID),
		httpclient.RequestParams{
			Method:    "GET",
			Redirects: 4,
		},
	)
	if err != nil || response == nil {
		return ""
	}
	defer response.Body.Close()

	finalURL := response.Request.URL.String()
	if matches := pinURLRegex.FindStringSubmatch(finalURL); len(matches) > 1 {
		return matches[1]
	}

	return ""
}

func (h *Handler) processMedia() ([]gotgbot.InputMedia, string, func(), error) {
	ctx := lifecycle.ShutdownContext()
	var lastBody []byte
	var lastFetchErr error

	for attempt := 1; attempt <= pinFetchAttempts; attempt++ {
		htmlBody, err := h.fetchPinHTML()
		if err != nil {
			lastFetchErr = err
			var status *downloader.HTTPStatusError
			if errors.As(err, &status) && downloader.IsTerminalPageStatus(status.Code) {
				if status.Code == http.StatusTooManyRequests {
					return nil, "", nil, err
				}
				break
			}
			slog.Info("Failed to fetch Pinterest pin page", "Post", h.postID, "Attempt", attempt, "Error", err.Error())
			if attempt < pinFetchAttempts {
				if err := lifecycle.Wait(ctx, time.Duration(attempt)*pinFetchDelay); err != nil {
					return nil, "", nil, err
				}
			}
			continue
		}
		lastFetchErr = nil
		lastBody = htmlBody

		if pinData := h.extractPinData(htmlBody); pinData != nil {
			if medias, cleanup := h.processPinMedia(pinData); medias != nil {
				return medias, getCaption(pinData), cleanup, nil
			}
			return nil, "", nil, nil
		}

		if attempt < pinFetchAttempts {
			if err := lifecycle.Wait(ctx, pinFetchDelay); err != nil {
				return nil, "", nil, err
			}
		}
	}

	if pinData := h.extractMetadataPinData(lastBody); pinData != nil {
		if medias, cleanup := h.processPinMedia(pinData); medias != nil {
			slog.Info("Pinterest pin data recovered from page metadata", "Post", h.postID)
			return medias, getCaption(pinData), cleanup, nil
		}
	}

	if pinData := h.fetchOEmbedPinData(); pinData != nil {
		if medias, cleanup := h.processPinMedia(pinData); medias != nil {
			slog.Info("Pinterest pin data recovered from oEmbed", "Post", h.postID)
			return medias, getCaption(pinData), cleanup, nil
		}
	}

	if lastFetchErr != nil {
		slog.Error("Failed to extract Pinterest pin data", "Post", h.postID, "Error", lastFetchErr.Error())
	} else {
		slog.Error("Failed to extract Pinterest pin data", "Post", h.postID)
	}
	if lastFetchErr != nil {
		return nil, "", nil, lastFetchErr
	}
	return nil, "", nil, fmt.Errorf("could not extract Pinterest pin data")
}

func (h *Handler) fetchPinHTML() ([]byte, error) {
	headers := downloader.CloneHeaders(downloader.GenericHeaders)
	headers["Accept"] = "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8"
	headers["Accept-Language"] = "en-US,en;q=0.9"
	headers["Sec-Fetch-Dest"] = "document"
	headers["Sec-Fetch-Mode"] = "navigate"
	headers["Sec-Fetch-Site"] = "none"
	headers["Upgrade-Insecure-Requests"] = "1"

	response, err := httpclient.Request(
		fmt.Sprintf("https://www.pinterest.com/pin/%s/", h.postID),
		httpclient.RequestParams{
			Method:  "GET",
			Headers: headers,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	if response == nil || response.Body == nil {
		return nil, fmt.Errorf("missing Pinterest response body")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, &downloader.HTTPStatusError{Code: response.StatusCode, URL: fmt.Sprintf("https://www.pinterest.com/pin/%s/", h.postID)}
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	return body, nil
}

func (h *Handler) fetchOEmbedPinData() *PinData {
	oembedURL := fmt.Sprintf("https://www.pinterest.com/oembed.json?url=https://www.pinterest.com/pin/%s/", h.postID)
	response, err := httpclient.Request(oembedURL, httpclient.RequestParams{
		Method:  "GET",
		Headers: downloader.GenericHeaders,
	})
	if err != nil || response == nil || response.Body == nil {
		return nil
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil
	}

	var payload struct {
		Title        string `json:"title"`
		AuthorName   string `json:"author_name"`
		AuthorURL    string `json:"author_url"`
		ThumbnailURL string `json:"thumbnail_url"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil || payload.ThumbnailURL == "" {
		return nil
	}

	origURL := strings.Replace(payload.ThumbnailURL, "/236x/", "/originals/", 1)
	pinData := &PinData{
		ImagesOrig:    &ImageDetails{URL: origURL},
		ImageLargeURL: payload.ThumbnailURL,
		Title:         strings.TrimSpace(payload.Title),
	}
	if username := strings.Trim(strings.TrimPrefix(strings.TrimPrefix(payload.AuthorURL, "https://www.pinterest.com/"), "http://www.pinterest.com/"), "/"); username != "" {
		pinData.Pinner = &Pinner{Username: username}
	}
	return pinData
}

func (h *Handler) extractPinData(htmlBody []byte) *PinData {
	payloads := extractRelayPayloads(htmlBody)
	if len(payloads) == 0 {
		return nil
	}

	merged := &PinData{}
	found := false

	for _, payload := range payloads {
		var relay RelayResponse
		if err := json.Unmarshal(payload, &relay); err != nil {
			slog.Error("Failed to unmarshal Pinterest relay data", "Post", h.postID, "Error", err.Error())
			continue
		}

		for _, query := range relay.Data {
			d := query.Data
			mergePinData(merged, &d)
			found = true
		}
	}

	if !found {
		return nil
	}

	return merged
}

func extractRelayPayloads(htmlBody []byte) [][]byte {
	const marker = "__PWS_RELAY_REGISTER_COMPLETED_REQUEST__"

	var payloads [][]byte
	for offset := 0; offset < len(htmlBody); {
		index := bytes.Index(htmlBody[offset:], []byte(marker))
		if index < 0 {
			break
		}

		position := offset + index + len(marker)
		offset = position

		callStart := bytes.IndexByte(htmlBody[position:], '(')
		if callStart < 0 {
			break
		}
		position += callStart + 1

		position = skipSpace(htmlBody, position)
		if position >= len(htmlBody) || htmlBody[position] != '"' {
			continue
		}
		position = skipQuoted(htmlBody, position)
		position = skipSpace(htmlBody, position)
		if position >= len(htmlBody) || htmlBody[position] != ',' {
			continue
		}
		position = skipSpace(htmlBody, position+1)

		end := jsonValueEnd(htmlBody, position)
		if end <= position {
			continue
		}

		payloads = append(payloads, htmlBody[position:end])
		offset = end
	}

	return payloads
}

func skipSpace(data []byte, position int) int {
	for position < len(data) {
		switch data[position] {
		case ' ', '\t', '\n', '\r':
			position++
		default:
			return position
		}
	}
	return position
}

func skipQuoted(data []byte, position int) int {
	position++
	for position < len(data) {
		switch data[position] {
		case '\\':
			position += 2
		case '"':
			return position + 1
		default:
			position++
		}
	}
	return len(data)
}

func jsonValueEnd(data []byte, position int) int {
	if position >= len(data) {
		return position
	}

	var open, close byte
	switch data[position] {
	case '{':
		open, close = '{', '}'
	case '[':
		open, close = '[', ']'
	case '"':
		return skipQuoted(data, position)
	default:
		return position
	}

	depth := 0
	for i := position; i < len(data); i++ {
		switch data[i] {
		case '"':
			i = skipQuoted(data, i) - 1
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(data)
}

type leafMetadata struct {
	Headline    string `json:"headline"`
	ArticleBody string `json:"articleBody"`
	Image       any    `json:"image"`
	Author      struct {
		AlternateName string `json:"alternateName"`
	} `json:"author"`
}

func (h *Handler) extractMetadataPinData(htmlBody []byte) *PinData {
	if len(htmlBody) == 0 {
		return nil
	}

	for _, match := range ldJSONRegex.FindAllSubmatch(htmlBody, -1) {
		if len(match) < 2 {
			continue
		}

		var metadata leafMetadata
		if err := json.Unmarshal(match[1], &metadata); err != nil {
			continue
		}

		imageURL := firstURL(metadata.Image)
		if imageURL == "" {
			continue
		}

		pinData := &PinData{
			ImagesOrig:  &ImageDetails{URL: imageURL},
			Title:       metadata.Headline,
			Description: metadata.ArticleBody,
		}
		if metadata.Author.AlternateName != "" {
			pinData.Pinner = &Pinner{Username: metadata.Author.AlternateName}
		}
		return pinData
	}

	imageURL := htmlMetaContent(htmlBody, "og:image")
	if imageURL == "" {
		return nil
	}

	return &PinData{
		ImagesOrig: &ImageDetails{URL: imageURL},
		Title:      htmlMetaContent(htmlBody, "og:title"),
	}
}

func firstURL(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []any:
		for _, item := range v {
			if url := firstURL(item); url != "" {
				return url
			}
		}
	case map[string]any:
		url, _ := v["url"].(string)
		return url
	}
	return ""
}

func htmlMetaContent(htmlBody []byte, property string) string {
	for _, tag := range metaTagRegex.FindAll(htmlBody, -1) {
		matched := false
		content := ""
		for _, attribute := range metaAttrRegex.FindAllSubmatch(tag, -1) {
			name := string(attribute[1])
			value := html.UnescapeString(string(attribute[2]))
			switch name {
			case "property", "name":
				if value == property {
					matched = true
				}
			case "content":
				content = value
			}
		}
		if matched && content != "" {
			return content
		}
	}
	return ""
}

func mergePinData(dst, src *PinData) {
	if src.Description != "" {
		dst.Description = src.Description
	}
	if src.Title != "" {
		dst.Title = src.Title
	}
	if src.GridTitle != "" {
		dst.GridTitle = src.GridTitle
	}
	if src.CloseupUnifiedTitle != "" {
		dst.CloseupUnifiedTitle = src.CloseupUnifiedTitle
	}
	if src.ImageLargeURL != "" {
		dst.ImageLargeURL = src.ImageLargeURL
	}
	if src.ImagesOrig != nil && src.ImagesOrig.URL != "" {
		dst.ImagesOrig = src.ImagesOrig
	}
	if src.Pinner != nil && src.Pinner.Username != "" {
		dst.Pinner = src.Pinner
	}
	if src.NativeCreator != nil && src.NativeCreator.Username != "" {
		dst.NativeCreator = src.NativeCreator
	}
	if src.Videos != nil {
		if dst.Videos == nil || pickBestVideo(src.Videos) != nil {
			dst.Videos = src.Videos
		}
	}
	if src.CarouselData != nil && len(src.CarouselData.CarouselSlots) > 0 {
		dst.CarouselData = src.CarouselData
	}
	if src.StoryPinData != nil && len(src.StoryPinData.Pages) > 0 {
		if dst.StoryPinData == nil {
			dst.StoryPinData = src.StoryPinData
		} else {
			for i, srcPage := range src.StoryPinData.Pages {
				if i < len(dst.StoryPinData.Pages) {
					dstPage := &dst.StoryPinData.Pages[i]
					if len(srcPage.Blocks) > len(dstPage.Blocks) ||
						(len(srcPage.Blocks) == len(dstPage.Blocks) && blocksFillScore(srcPage.Blocks) > blocksFillScore(dstPage.Blocks)) {
						*dstPage = srcPage
					}
				} else {
					dst.StoryPinData.Pages = append(dst.StoryPinData.Pages, srcPage)
				}
			}
		}
	}
}

func blocksFillScore(blocks []StoryPinBlock) int {
	score := 0
	for i := range blocks {
		if blocks[i].bestImageURL() != "" || blocks[i].VideoDataV2 != nil {
			score++
		}
	}
	return score
}

func pinImageURL(pinData *PinData) string {
	if pinData.ImagesOrig != nil && pinData.ImagesOrig.URL != "" {
		return pinData.ImagesOrig.URL
	}
	return pinData.ImageLargeURL
}

func (h *Handler) processPinMedia(pinData *PinData) ([]gotgbot.InputMedia, func()) {
	if pinData.StoryPinData != nil && len(pinData.StoryPinData.Pages) > 0 {
		return h.handleStoryPin(pinData)
	}

	if pinData.CarouselData != nil && len(pinData.CarouselData.CarouselSlots) > 0 {
		return h.handleCarousel(pinData)
	}

	if pinData.Videos != nil {
		if medias, cleanup := h.handleVideo(pinData); medias != nil {
			return medias, cleanup
		}
	}

	return h.handleImage(pinData)
}

func (h *Handler) handleVideo(pinData *PinData) ([]gotgbot.InputMedia, func()) {
	video := pickBestVideo(pinData.Videos)
	if video == nil {
		return nil, nil
	}

	if strings.HasSuffix(video.URL, ".m3u8") {
		return h.handleHLSVideo(video)
	}

	stream, cleanup, err := downloader.FetchStreamFromURL(video.URL)
	if err != nil {
		slog.Error("Failed to download Pinterest video", "Post", h.postID, "Error", err.Error())
		return nil, nil
	}

	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Pinterest_%s", h.postID))
	media := &gotgbot.InputMediaVideo{
		Media:             downloader.InputFileFromReader(filename, stream),
		Thumbnail:         h.downloadThumbnail(video.Thumbnail, filename),
		SupportsStreaming: true,
		Width:             int64(video.Width),
		Height:            int64(video.Height),
		Duration:          int64(video.Duration),
	}

	return []gotgbot.InputMedia{media}, cleanup
}

func (h *Handler) handleHLSVideo(video *VideoVariant) ([]gotgbot.InputMedia, func()) {
	file, cleanup, err := downloader.FetchM3U8ToFile(video.URL, nil, nil)
	if err != nil {
		slog.Error("Failed to download Pinterest HLS video", "Post", h.postID, "Error", err.Error())
		return nil, nil
	}

	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Pinterest_%s", h.postID))
	media := &gotgbot.InputMediaVideo{
		Media:             downloader.InputFileFromReader(filename, file),
		Thumbnail:         h.downloadThumbnail(video.Thumbnail, filename),
		SupportsStreaming: true,
		Width:             int64(video.Width),
		Height:            int64(video.Height),
		Duration:          int64(video.Duration),
	}

	return []gotgbot.InputMedia{media}, cleanup
}

func (h *Handler) downloadThumbnail(thumbnailURL, filename string) gotgbot.InputFile {
	if thumbnailURL == "" {
		return nil
	}
	thumbnail, err := downloader.FetchThumbnail(lifecycle.ShutdownContext(), thumbnailURL, downloader.ThumbnailOptions{Filename: filename})
	if err != nil {
		slog.Info("Failed to prepare thumbnail", "Post", h.postID, "Error", err.Error())
	}
	return thumbnail
}

func (h *Handler) handleImage(pinData *PinData) ([]gotgbot.InputMedia, func()) {
	candidates := make([]string, 0, 2)
	if pinData.ImagesOrig != nil && pinData.ImagesOrig.URL != "" {
		candidates = append(candidates, pinData.ImagesOrig.URL)
	}
	if pinData.ImageLargeURL != "" && (len(candidates) == 0 || pinData.ImageLargeURL != candidates[0]) {
		candidates = append(candidates, pinData.ImageLargeURL)
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	var (
		stream  io.ReadCloser
		cleanup func()
		err     error
	)
	for _, candidate := range candidates {
		stream, cleanup, err = downloader.FetchStreamFromURL(candidate)
		if err == nil {
			break
		}
	}
	if err != nil {
		slog.Error("Failed to download Pinterest image", "Post", h.postID, "Error", err.Error())
		return nil, nil
	}

	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Pinterest_%s", h.postID))
	return []gotgbot.InputMedia{&gotgbot.InputMediaPhoto{
		Media: downloader.InputFileFromReader(filename, stream),
	}}, cleanup
}

func (h *Handler) handleStoryPin(pinData *PinData) ([]gotgbot.InputMedia, func()) {
	var allBlocks []StoryPinBlock
	for _, page := range pinData.StoryPinData.Pages {
		allBlocks = append(allBlocks, page.Blocks...)
	}

	if len(allBlocks) == 0 {
		return nil, nil
	}

	fallbackImage := pinImageURL(pinData)
	fallbackIndex := -1
	for i, block := range allBlocks {
		if block.Typename == "StoryPinImageBlock" {
			fallbackIndex = i
			break
		}
	}

	results := downloader.DownloadAllMedia(allBlocks, func(index int, block StoryPinBlock) (gotgbot.InputMedia, func(), error) {
		switch block.Typename {
		case "StoryPinVideoBlock":
			video := h.extractStoryVideoVariant(block.VideoDataV2)
			if video == nil {
				return nil, nil, fmt.Errorf("no video variant found")
			}

			var stream io.ReadCloser
			var cleanup func()
			var err error
			if strings.HasSuffix(video.URL, ".m3u8") {
				file, fileCleanup, fileErr := downloader.FetchM3U8ToFile(video.URL, nil, nil)
				if fileErr != nil {
					return nil, nil, fileErr
				}
				return &gotgbot.InputMediaVideo{
					Media:             downloader.InputFileFromReader(utils.SanitizeString(fmt.Sprintf("SmudgeLord-Pinterest_%d_%s", index, h.postID)), file),
					SupportsStreaming: true,
					Width:             int64(video.Width),
					Height:            int64(video.Height),
					Duration:          int64(video.Duration),
				}, fileCleanup, nil
			}
			stream, cleanup, err = downloader.FetchStreamFromURL(video.URL)
			if err != nil {
				return nil, nil, err
			}

			filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Pinterest_%d_%s", index, h.postID))
			media := &gotgbot.InputMediaVideo{
				Media:             downloader.InputFileFromReader(filename, stream),
				Thumbnail:         h.downloadThumbnail(video.Thumbnail, filename),
				SupportsStreaming: true,
				Width:             int64(video.Width),
				Height:            int64(video.Height),
				Duration:          int64(video.Duration),
			}

			return media, cleanup, nil

		case "StoryPinImageBlock":
			imageURL := block.bestImageURL()
			if imageURL == "" && index == fallbackIndex {
				imageURL = fallbackImage
			}
			if imageURL == "" {
				return nil, nil, fmt.Errorf("no image URL found")
			}

			stream, cleanup, err := downloader.FetchStreamFromURL(imageURL)
			if err != nil {
				return nil, nil, err
			}

			filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Pinterest_%d_%s", index, h.postID))
			return &gotgbot.InputMediaPhoto{
				Media: downloader.InputFileFromReader(filename, stream),
			}, cleanup, nil

		default:
			return nil, nil, nil
		}
	})

	collection := downloader.CollectMediaResults(results, downloader.AllowPartial)
	for _, result := range collection.Failures {
		slog.Error("Failed to download story pin media", "Post", h.postID, "Index", result.Index, "Error", result.Err.Error())
	}
	h.incomplete = h.incomplete || collection.Incomplete
	return collection.Medias, collection.Cleanup
}

func (h *Handler) handleCarousel(pinData *PinData) ([]gotgbot.InputMedia, func()) {
	slots := pinData.CarouselData.CarouselSlots

	results := downloader.DownloadAllMedia(slots, func(index int, slot CarouselSlot) (gotgbot.InputMedia, func(), error) {
		if slot.Videos != nil {
			video := pickBestVideo(slot.Videos)
			if video != nil {
				var stream io.ReadCloser
				var cleanup func()
				var err error
				if strings.HasSuffix(video.URL, ".m3u8") {
					file, fileCleanup, fileErr := downloader.FetchM3U8ToFile(video.URL, nil, nil)
					if fileErr != nil {
						return nil, nil, fileErr
					}
					filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Pinterest_%d_%s", index, h.postID))
					return &gotgbot.InputMediaVideo{
						Media:             downloader.InputFileFromReader(filename, file),
						SupportsStreaming: true,
						Width:             int64(video.Width),
						Height:            int64(video.Height),
						Duration:          int64(video.Duration),
					}, fileCleanup, nil
				}
				stream, cleanup, err = downloader.FetchStreamFromURL(video.URL)
				if err != nil {
					return nil, nil, err
				}

				filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Pinterest_%d_%s", index, h.postID))
				return &gotgbot.InputMediaVideo{
					Media:             downloader.InputFileFromReader(filename, stream),
					SupportsStreaming: true,
					Width:             int64(video.Width),
					Height:            int64(video.Height),
					Duration:          int64(video.Duration),
				}, cleanup, nil
			}
		}

		imageURL := ""
		if slot.ImagesOrig != nil && slot.ImagesOrig.URL != "" {
			imageURL = slot.ImagesOrig.URL
		}
		if imageURL == "" {
			return nil, nil, fmt.Errorf("no media found in carousel slot")
		}

		stream, cleanup, err := downloader.FetchStreamFromURL(imageURL)
		if err != nil {
			return nil, nil, err
		}

		filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Pinterest_%d_%s", index, h.postID))
		return &gotgbot.InputMediaPhoto{
			Media: downloader.InputFileFromReader(filename, stream),
		}, cleanup, nil
	})

	collection := downloader.CollectMediaResults(results, downloader.AllowPartial)
	for _, result := range collection.Failures {
		slog.Error("Failed to download carousel media", "Post", h.postID, "Index", result.Index, "Error", result.Err.Error())
	}
	h.incomplete = h.incomplete || collection.Incomplete
	return collection.Medias, collection.Cleanup
}

func pickBestVideo(videos *PinVideos) *VideoVariant {
	if videos == nil {
		return nil
	}
	lists := []VideoList{videos.VideoList, videos.VideoListCamel}
	for _, list := range lists {
		candidates := []*VideoVariant{
			list.V1080P,
			list.V1080PCamel,
			list.V720P,
			list.V720PCamel,
			list.V480P,
			list.V480PCamel,
			list.V360P,
			list.V360PCamel,
			list.V240P,
			list.V240PCamel,
			list.VEXP7,
			list.VEXP6,
			list.VEXP5,
			list.VEXP4,
			list.VEXP3,
			list.VEXP2,
			list.VEXP1,
			list.VEXP0,
			list.VHLSV4,
			list.VHLSV4Camel,
			list.VHLSV3,
			list.VHLSV3Mobile,
		}
		for _, v := range candidates {
			if v != nil && v.URL != "" {
				return v
			}
		}
	}

	for _, u := range videos.VideoURLs {
		if strings.HasSuffix(u, ".mp4") {
			return &VideoVariant{URL: u}
		}
	}
	for _, u := range videos.VideoURLs {
		if strings.HasSuffix(u, ".m3u8") {
			return &VideoVariant{URL: u}
		}
	}

	return nil
}

func (h *Handler) extractStoryVideoVariant(vData *VideoDataV2) *VideoVariant {
	if vData == nil {
		return nil
	}

	candidates := []*VideoVariant{}
	if vData.VideoList720P != nil && vData.VideoList720P.V720P != nil {
		candidates = append(candidates, vData.VideoList720P.V720P)
	}
	if vData.VHLSV4VideoList != nil && vData.VHLSV4VideoList.VHLSV4 != nil {
		candidates = append(candidates, vData.VHLSV4VideoList.VHLSV4)
	}
	if vData.VideoListMobile != nil && vData.VideoListMobile.VHLSV3Mobile != nil {
		candidates = append(candidates, vData.VideoListMobile.VHLSV3Mobile)
	}
	if vData.VideoList != nil && vData.VideoList.VHLSV3Mobile != nil {
		candidates = append(candidates, vData.VideoList.VHLSV3Mobile)
	}

	for _, v := range candidates {
		if v != nil && v.URL != "" {
			return v
		}
	}

	return nil
}

func getCaption(pinData *PinData) string {
	var sb strings.Builder

	username := ""
	if pinData.Pinner != nil && pinData.Pinner.Username != "" {
		username = pinData.Pinner.Username
	} else if pinData.NativeCreator != nil && pinData.NativeCreator.Username != "" {
		username = pinData.NativeCreator.Username
	}

	if username != "" {
		escapedUsername := html.EscapeString(username)
		fmt.Fprintf(&sb, "<a href='pinterest.com/%s'><b>%s</b></a>", escapedUsername, escapedUsername)
	}

	title := pinData.CloseupUnifiedTitle
	if title == "" {
		title = pinData.GridTitle
	}
	if title == "" {
		title = pinData.Title
	}

	if title != "" {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(html.EscapeString(title))
	}

	if pinData.Description != "" && pinData.Description != title {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(html.EscapeString(pinData.Description))
	}

	return sb.String()
}
