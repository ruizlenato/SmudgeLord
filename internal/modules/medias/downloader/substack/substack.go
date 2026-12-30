// Package substack implements a Substack media downloader.
package substack

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

func Handle(text string, _ downloader.Options) downloader.PostInfo {
	handler := &Handler{}
	if !handler.setPostID(text) {
		return downloader.PostInfo{}
	}

	cacheID := fmt.Sprintf("substack:%s", handler.postID)
	key := downloader.NewMediaCacheKey(downloader.CacheSubstack, cacheID)
	if postInfo, found, err := downloader.GetMediaCache(key); err == nil && found {
		return postInfo
	}

	data, err := handler.getSubstackData()
	if err != nil {
		return downloader.NewErrorPostInfo(cacheID, err)
	}
	if data == nil {
		return downloader.NewUnavailablePostInfo(cacheID)
	}

	medias, cleanup, incomplete := handler.processMedia(data)
	if len(medias) == 0 && !incomplete {
		return downloader.PostInfo{ID: cacheID, Status: downloader.PostNoMedia, Cleanup: cleanup}
	}

	return key.Bind(downloader.NewMediaPostInfo(downloader.PostInfo{
		ID:      cacheID,
		Medias:  medias,
		Caption: getCaption(data),
		Cleanup: cleanup,
	}, incomplete))
}

func (h *Handler) setPostID(url string) bool {
	matches := regexp.MustCompile(`(?:^|/)c-(\d+)(?:[/?#]|$)`).FindStringSubmatch(url)
	if len(matches) != 2 {
		return false
	}

	h.postID = matches[1]
	return true
}

func (h *Handler) getSubstackData() (APIData, error) {
	endpoint := "https://substack.com/api/v1/reader/comment/" + h.postID
	response, err := httpclient.Request(endpoint, httpclient.RequestParams{
		Method: "GET",
		Headers: map[string]string{
			"User-Agent": downloader.GenericHeaders["User-Agent"],
			"Accept":     "application/json",
		},
	})
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusNotFound {
			var failure struct {
				Error string `json:"error"`
			}
			if json.NewDecoder(response.Body).Decode(&failure) == nil && failure.Error == "Comment not found" {
				return nil, nil
			}
		}
		return nil, &downloader.HTTPStatusError{Code: response.StatusCode, URL: endpoint}
	}
	var data APIData
	if err := json.NewDecoder(response.Body).Decode(&data); err != nil {
		return nil, err
	}
	if data == nil || data.Item.Comment.ID == 0 {
		return nil, fmt.Errorf("missing Substack comment")
	}
	return data, nil
}

func getCaption(data APIData) string {
	body := html.EscapeString(data.Item.Comment.Body)
	name := html.EscapeString(data.Item.Comment.Name)
	handle := strings.TrimPrefix(data.Item.Comment.Handle, "@")
	escapedHandle := html.EscapeString(handle)

	switch {
	case name != "" && escapedHandle != "":
		return fmt.Sprintf("<b><a href='https://substack.com/@%s'>%s</a></b>:\n%s", escapedHandle, name, body)
	case name != "":
		return fmt.Sprintf("<b>%s</b>:\n%s", name, body)
	case escapedHandle != "":
		return fmt.Sprintf("<b>@%s</b>:\n%s", escapedHandle, body)
	default:
		return body
	}
}

func (h *Handler) processMedia(data APIData) ([]gotgbot.InputMedia, func(), bool) {
	medias := make([]gotgbot.InputMedia, 0, len(data.Item.Comment.Attachments))
	cleanups := make([]func(), 0, len(data.Item.Comment.Attachments))
	incomplete := false
	for i, attachment := range data.Item.Comment.Attachments {
		if attachment.Type != "image" || attachment.ImageURL == "" {
			continue
		}

		stream, cleanup, err := h.downloadAttachmentImage(attachment.ImageURL)
		if err != nil {
			incomplete = true
			slog.Error("Failed to download Substack image",
				"Post Info", h.postID,
				"Index", i,
				"Image URL", attachment.ImageURL,
				"Error", err.Error())
			continue
		}

		filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Substack_%d_%s", i, h.postID))
		medias = append(medias, &gotgbot.InputMediaPhoto{
			Media: downloader.InputFileFromReader(filename, stream),
		})
		cleanups = append(cleanups, cleanup)
	}

	return medias, downloader.CombineCleanups(cleanups...), incomplete
}

func (h *Handler) downloadAttachmentImage(imageURL string) (io.ReadCloser, func(), error) {
	var lastErr error
	for _, candidate := range buildImageCandidates(imageURL) {
		stream, cleanup, err := downloader.FetchStreamFromURL(candidate)
		if err == nil {
			return stream, cleanup, nil
		}
		if cleanup != nil {
			cleanup()
		}
		lastErr = err
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("no valid image candidates")
	}
	return nil, nil, lastErr
}

func buildImageCandidates(imageURL string) []string {
	trimmed := strings.TrimSpace(imageURL)
	if trimmed == "" {
		return nil
	}

	candidates := []string{trimmed}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return candidates
	}

	ext := strings.ToLower(path.Ext(parsed.Path))
	if strings.HasSuffix(parsed.Host, "substack-post-media.s3.amazonaws.com") || ext == ".heic" || ext == ".heif" {
		cdnURL := "https://substackcdn.com/image/fetch/f_auto,q_auto:good/" + url.PathEscape(trimmed)
		candidates = []string{cdnURL, trimmed}
	}

	return candidates
}
