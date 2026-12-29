// Package xiaohongshu implements a Xiaohongshu (Little Red Book) media downloader.
package xiaohongshu

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

var (
	postIDRegex    = regexp.MustCompile(`/(?:explore|item)/(\w+)`)
	scriptRegex    = regexp.MustCompile(`(?s)<script[^>]*>\s*window\.__INITIAL_STATE__\s*=\s*(.+?)</script>`)
	undefinedRegex = regexp.MustCompile(`([:,\[])\s*undefined\b`)
)

func mobileHeaders() map[string]string {
	headers := downloader.CloneHeaders(downloader.GenericHeaders)
	headers["User-Agent"] = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"
	delete(headers, "Sec-Ch-UA")
	delete(headers, "Sec-Ch-UA-Mobile")
	delete(headers, "Sec-Ch-UA-Platform")
	return headers
}

func Handle(text string, _ downloader.Options) downloader.PostInfo {
	handler := &Handler{}
	postURL := handler.setPostID(text)
	if postURL == "" {
		return downloader.PostInfo{}
	}

	if postInfo, err := downloader.GetMediaCache(handler.postID); err == nil {
		return postInfo
	}

	noteData, ok := handler.getNoteData(postURL)
	if !ok {
		return downloader.PostInfo{}
	}

	handler.username = noteData.User.displayName()

	switch noteData.Type {
	case "video":
		medias, cleanup := handler.handleVideo(noteData)
		return downloader.PostInfo{
			ID:      handler.postID,
			Medias:  medias,
			Caption: getCaption(noteData),
			Cleanup: cleanup,
		}
	case "normal":
		medias, cleanup, incomplete := handler.handleImages(noteData)
		return downloader.PostInfo{
			ID:         handler.postID,
			Medias:     medias,
			Caption:    getCaption(noteData),
			Cleanup:    cleanup,
			Incomplete: incomplete,
		}
	default:
		return downloader.PostInfo{}
	}
}

func (h *Handler) setPostID(text string) string {
	postURL := h.getPostURL(text)
	if postURL == "" {
		return ""
	}

	if matches := postIDRegex.FindStringSubmatch(postURL); len(matches) > 1 {
		h.postID = matches[1]
		return postURL
	}
	return ""
}

func (h *Handler) getPostURL(text string) string {
	if strings.Contains(text, "xhslink") {
		retryCaller := downloader.DefaultRetryCaller()

		response, err := retryCaller.Request(text, httpclient.RequestParams{
			Headers:   mobileHeaders(),
			Method:    "GET",
			Redirects: 10,
		})
		if err != nil {
			return ""
		}
		defer response.Body.Close()

		body, err := io.ReadAll(response.Body)
		if err == nil && len(body) > 0 {
			h.prefetchedBody = body
		}

		text = response.Request.URL.String()
		parsedURL, err := url.Parse(text)
		if err != nil {
			slog.Error("Error parsing URL",
				"Error", err)
			return ""
		}
		if parsedURL.Query().Has("redirectPath") {
			text = parsedURL.Query().Get("redirectPath")
			h.prefetchedBody = nil
		}
	}

	return text
}

func (h *Handler) getNoteData(postURL string) (NoteBody, bool) {
	if len(h.prefetchedBody) > 0 {
		if noteData, ok := h.extractNoteFromHTML(h.prefetchedBody); ok {
			return noteData, true
		}
	}

	mobileURL := strings.Replace(postURL, "/explore/", "/discovery/item/", 1)
	if body := h.fetchPage(mobileURL, mobileHeaders()); len(body) > 0 {
		if noteData, ok := h.extractNoteFromHTML(body); ok {
			return noteData, true
		}
	}

	exploreURL := strings.Replace(postURL, "/discovery/item/", "/explore/", 1)
	if body := h.fetchPage(exploreURL, downloader.GenericHeaders); len(body) > 0 {
		if noteData, ok := h.extractNoteFromHTML(body); ok {
			return noteData, true
		}
	}

	return NoteBody{}, false
}

func (h *Handler) fetchPage(pageURL string, headers map[string]string) []byte {
	response, err := httpclient.Request(pageURL, httpclient.RequestParams{
		Method:    "GET",
		Headers:   headers,
		Redirects: 10,
	})
	if err != nil {
		return nil
	}
	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		slog.Error("Failed to read response body",
			"Post Info", []string{h.username, h.postID},
			"Error", err.Error())
		return nil
	}
	return body
}

func (h *Handler) extractNoteFromHTML(body []byte) (NoteBody, bool) {
	matches := scriptRegex.FindSubmatch(body)
	if len(matches) < 2 {
		return NoteBody{}, false
	}

	rawJSON := undefinedRegex.ReplaceAll(matches[1], []byte("${1}null"))
	var data XiaohongshuData
	if err := json.Unmarshal(rawJSON, &data); err != nil {
		slog.Error("Error unmarshalling JSON to struct",
			"Error", err)
		return NoteBody{}, false
	}

	if note, exists := data.Note.NoteDetailMap[h.postID]; exists && note.Note.Type != "" {
		return note.Note, true
	}

	mobileNote := data.NoteData.Data.NoteData
	if mobileNote.Type != "" && (mobileNote.NoteID == "" || mobileNote.NoteID == h.postID) {
		return mobileNote, true
	}

	return NoteBody{}, false
}

func getCaption(noteData NoteBody) string {
	caption := fmt.Sprintf("<b>%s</b>:", html.EscapeString(noteData.User.displayName()))
	if noteData.Title != "" {
		caption += fmt.Sprintf("\n<b>%s</b>", html.EscapeString(noteData.Title))
	}
	if noteData.Desc != "" {
		caption += fmt.Sprintf("\n%s", html.EscapeString(noteData.Desc))
	}

	return caption
}

func (h *Handler) handleVideo(noteData NoteBody) ([]gotgbot.InputMedia, func()) {
	videoInfo := h.findFirstAvailableVideoFormat(noteData.Video.Media.Stream)
	if videoInfo == nil {
		slog.Error("No valid video format found",
			"Post Info", []string{h.username, h.postID})
		return nil, nil
	}

	stream, cleanup, err := fetchVideoWithFallback(videoInfo)
	if err != nil {
		slog.Error("Failed to download video",
			"Post Info", []string{h.username, h.postID},
			"Error", err.Error())
		return nil, nil
	}

	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Xiaohongshu_%s_%s", h.username, h.postID))
	return []gotgbot.InputMedia{&gotgbot.InputMediaVideo{
		Media:             downloader.InputFileFromReader(filename, stream),
		Width:             int64(videoInfo.Width),
		Height:            int64(videoInfo.Height),
		Duration:          int64(videoInfo.Duration / 1000),
		SupportsStreaming: true,
	}}, cleanup
}

func fetchVideoWithFallback(videoInfo VideoInfo) (io.ReadCloser, func(), error) {
	candidates := make([]string, 0, 1+len(videoInfo.BackupURLs))
	if videoInfo.MasterURL != "" {
		candidates = append(candidates, videoInfo.MasterURL)
	}
	candidates = append(candidates, videoInfo.BackupURLs...)

	var lastErr error
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		stream, cleanup, err := downloader.FetchStreamFromURL(candidate)
		if err == nil {
			return stream, cleanup, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no video stream URL available")
	}
	return nil, nil, lastErr
}

func (h *Handler) findFirstAvailableVideoFormat(stream VideoStream) VideoInfo {
	formats := [][]VideoInfo{
		stream.H264,
		stream.H265,
		stream.Av1,
		stream.H266,
	}

	for _, format := range formats {
		for _, candidate := range format {
			if candidate != nil && (candidate.MasterURL != "" || len(candidate.BackupURLs) > 0) {
				return candidate
			}
		}
	}
	return nil
}

func (h *Handler) handleImages(noteData NoteBody) ([]gotgbot.InputMedia, func(), bool) {
	mediaCount := len(noteData.ImageList)
	mediaItems := make([]gotgbot.InputMedia, mediaCount)

	results := downloader.DownloadAllMedia(noteData.ImageList, func(index int, media Images) (gotgbot.InputMedia, func(), error) {
		if media.LivePhoto {
			if videoInfo := h.findFirstAvailableVideoFormat(media.Stream); videoInfo != nil {
				stream, cleanup, err := fetchVideoWithFallback(videoInfo)
				if err == nil {
					sanitized := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Xiaohongshu_%d_%s_%s", index, h.username, h.postID))
					return &gotgbot.InputMediaVideo{
						Media:             downloader.InputFileFromReader(sanitized, stream),
						SupportsStreaming: true,
					}, cleanup, nil
				}
			}
		}

		mediaURL := media.bestURL()
		if mediaURL == "" {
			return nil, nil, fmt.Errorf("no image URL available")
		}

		stream, cleanup, err := downloader.FetchStreamFromURL(mediaURL)
		if err != nil {
			slog.Error("Failed to download image",
				"Post Info", []string{h.username, h.postID},
				"Error", err.Error())
			return nil, nil, err
		}

		sanitized := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Xiaohongshu_%d_%s_%s", index, h.username, h.postID))
		return &gotgbot.InputMediaPhoto{
			Media: downloader.InputFileFromReader(sanitized, stream),
		}, cleanup, nil
	})

	var cleanups []func()
	var incomplete bool
	for _, result := range results {
		if result.Err != nil {
			incomplete = true
			slog.Error("Failed to download media in carousel",
				"Post Info", []string{h.username, h.postID},
				"Media Count", result.Index,
				"Error", result.Err.Error())
			continue
		}
		if result.Cleanup != nil {
			cleanups = append(cleanups, result.Cleanup)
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

	return nonNil, downloader.CombineCleanups(cleanups...), incomplete
}
