// Package reddit implements a Reddit media downloader.
package reddit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/grafov/m3u8"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/images"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	redlibPageTimeout             = 30 * time.Second
	redlibMediaTimeout            = 3 * time.Minute
	redlibThumbnailTimeout        = 10 * time.Second
	redlibInstanceCooldown        = 2 * time.Minute
	maxConcurrentGalleryDownloads = 4
)

var (
	redlibInstances = []string{
		"https://redlib.utilibre.org",
		"https://safereddit.com",
	}
	redlibFallbackInstances = []string{
		"https://red.artemislena.eu",
	}
)

type redlibClientPair struct {
	page  *http.Client
	media *http.Client
}

var (
	redlibRouteCounter uint64
	redlibClientsMu    sync.Mutex
	redlibClients      = make(map[string]redlibClientPair)
	redlibFailedUntil  = make(map[string]time.Time)
)

func getRedlibClients(instance string) redlibClientPair {
	redlibClientsMu.Lock()
	defer redlibClientsMu.Unlock()

	if pair, exists := redlibClients[instance]; exists {
		return pair
	}
	jar, _ := cookiejar.New(nil)
	if parsedURL, err := url.Parse(instance); err == nil {
		jar.SetCookies(parsedURL, []*http.Cookie{
			{Name: "show_nsfw", Value: "on", Path: "/"},
		})
	}
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   16,
	}
	pair := redlibClientPair{
		page: &http.Client{
			Jar:       jar,
			Transport: transport,
			Timeout:   redlibPageTimeout,
		},
		media: &http.Client{
			Jar:       jar,
			Transport: transport,
			Timeout:   redlibMediaTimeout,
		},
	}
	redlibClients[instance] = pair
	return pair
}

func isRedlibInstanceInCooldown(instance string) bool {
	redlibClientsMu.Lock()
	defer redlibClientsMu.Unlock()
	until, exists := redlibFailedUntil[instance]
	if !exists {
		return false
	}
	if time.Now().After(until) {
		delete(redlibFailedUntil, instance)
		return false
	}
	return true
}

func markRedlibInstanceFailed(instance string) {
	redlibClientsMu.Lock()
	redlibFailedUntil[instance] = time.Now().Add(redlibInstanceCooldown)
	redlibClientsMu.Unlock()
}

var (
	postInfoRegex      = regexp.MustCompile(`(?:www.)?reddit.com/(?:user|r)/([^/]+)/comments/([^/]+)`)
	shortPostRegex     = regexp.MustCompile(`(?:www\.)?reddit\.com/r/([^/]+)/s/([^/?#]+)`)
	postTypeRegex      = regexp.MustCompile(`(?s)post_type:\s*(\w+)`)
	mediaContentRegex  = regexp.MustCompile(`(?s)<div class="post_media_content">(.*?)</div>`)
	videoRegex         = regexp.MustCompile(`(?s)class="post_media_video.*?<source\s+src="([^"]+)"\s+type="video/mp4"`)
	playlistRegex      = regexp.MustCompile(`(?s)class="post_media_video.*?<source\s+src="([^"]+)"\s+type="application/vnd.apple.mpegurl"`)
	imageRegex         = regexp.MustCompile(`(?s)href="([^"]+).*?class="post_media_image"`)
	thumbRegex         = regexp.MustCompile(`(?s)class="post_media_video.*?poster="([^"]+)"`)
	videoDimsRegex     = regexp.MustCompile(`(?s)<video[^>]*width="(\d+)"[^>]*height="(\d+)"`)
	galleryRegex       = regexp.MustCompile(`(?s)alt="Gallery image"\s+src="([^"]+)"`)
	cleanupRegex       = regexp.MustCompile(`(?s)(?:#\d+|amp);`)
	postAuthorRegex    = regexp.MustCompile(`(?s)<a class="post_author.*?" href=".*?">([^"]+)</a>`)
	postSubredditRegex = regexp.MustCompile(`(?s)<a class="post_subreddit" href=".*?">([^"]+)</a>`)
	postTitleRegex     = regexp.MustCompile(`(?s)<h1 class="post_title">(?:.*?</a>)?([^<]+)</h1>`)
)

func Handle(text string, _ downloader.Options) downloader.PostInfo {
	handler := &Handler{}
	if !handler.setPostID(text) {
		return downloader.PostInfo{}
	}

	postID := fmt.Sprintf("%s/%s", handler.subreddit, handler.postID)

	if postInfo, err := downloader.GetMediaCache(postID); err == nil {
		return postInfo
	}

	medias, caption, noMedia, cleanup := handler.processMedia()
	if noMedia {
		return downloader.PostInfo{ID: postID, NoMedia: true, Cleanup: cleanup}
	}
	if medias == nil {
		return downloader.PostInfo{}
	}

	return downloader.PostInfo{
		ID:      postID,
		Medias:  medias,
		Caption: caption,
		Cleanup: cleanup,
	}
}

func (h *Handler) setPostID(url string) bool {
	matches := postInfoRegex.FindStringSubmatch(url)
	if len(matches) < 3 {
		shortMatches := shortPostRegex.FindStringSubmatch(url)
		if len(shortMatches) < 3 {
			return false
		}

		h.subreddit = shortMatches[1]

		resolvedURL, err := resolveRedditShortURL(url)
		if err != nil {
			slog.Warn("Reddit setPostID: failed to resolve short URL", "url", url, "error", err.Error())
			return false
		}

		matches = postInfoRegex.FindStringSubmatch(resolvedURL)
		if len(matches) < 3 {
			slog.Warn("Reddit setPostID: resolved URL does not contain post ID", "resolvedURL", resolvedURL)
			return false
		}
	}

	h.subreddit = matches[1]
	h.postID = matches[2]
	return true
}

func resolveRedditShortURL(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid reddit url: %w", err)
	}

	if parsed.Scheme == "" {
		parsed.Scheme = "https"
	}

	if parsed.Host == "" {
		parsed.Host = "www.reddit.com"
	}

	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		},
	}

	resp, err := httpclient.RetryWithBackoff(
		func() (*http.Response, error) { return client.Get(parsed.String()) },
		3, time.Second, 5*time.Second, 2,
	)
	if err != nil {
		return "", fmt.Errorf("failed to resolve redirect: %w", err)
	}
	defer resp.Body.Close()

	if resp.Request == nil || resp.Request.URL == nil {
		return "", fmt.Errorf("missing final redirected URL")
	}

	return resp.Request.URL.String(), nil
}

func (h *Handler) processMedia() ([]gotgbot.InputMedia, string, bool, func()) {
	medias, caption, noMedia, cleanup := h.getRedlibData()
	if medias != nil {
		return medias, caption, false, cleanup
	}
	if noMedia {
		return nil, "", true, cleanup
	}

	if data := h.getAPIData(); data != nil {
		if data.IsSelf {
			return nil, "", true, cleanup
		}
		medias, mediaCleanup, err := h.processAPIMedia(data)
		if err != nil {
			if mediaCleanup != nil {
				mediaCleanup()
			}
			return nil, "", false, cleanup
		}
		if medias == nil {
			return nil, "", false, cleanup
		}
		if len(medias) == 0 {
			return nil, "", false, cleanup
		}
		return medias, h.processAPICaption(data), false, downloader.CombineCleanups(cleanup, mediaCleanup)
	}

	return nil, "", false, cleanup
}

func (h *Handler) getRedlibData() ([]gotgbot.InputMedia, string, bool, func()) {
	postRef := fmt.Sprintf("%s/%s", h.subreddit, h.postID)
	startIdx := int(atomic.AddUint64(&redlibRouteCounter, 1)-1) % len(redlibInstances)

	ordered := make([]string, 0, len(redlibInstances)+len(redlibFallbackInstances))
	cooledDown := make([]string, 0, len(redlibInstances)+len(redlibFallbackInstances))
	for i := 0; i < len(redlibInstances); i++ {
		instance := redlibInstances[(startIdx+i)%len(redlibInstances)]
		if isRedlibInstanceInCooldown(instance) {
			cooledDown = append(cooledDown, instance)
			continue
		}
		ordered = append(ordered, instance)
	}
	for _, instance := range redlibFallbackInstances {
		if isRedlibInstanceInCooldown(instance) {
			cooledDown = append(cooledDown, instance)
			continue
		}
		ordered = append(ordered, instance)
	}
	ordered = append(ordered, cooledDown...)

	for _, instance := range ordered {
		targetURL := fmt.Sprintf("%s/r/%s/comments/%s", instance, h.subreddit, h.postID)

		response, err := h.fetchRedlibInstance(targetURL, instance)
		if err != nil {
			markRedlibInstanceFailed(instance)
			slog.Info("Redlib instance failed, trying next", "instance", instance, "post", postRef, "error", err.Error())
			continue
		}

		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			slog.Info("Reddit getRedlibData: failed reading response body",
				"post", postRef,
				"instance", instance,
				"error", err.Error())
			continue
		}

		postType := postTypeRegex.FindSubmatch(body)
		if len(postType) < 2 {
			continue
		}

		if string(postType[1]) == "self" {
			return nil, "", true, nil
		}

		if string(postType[1]) == "video" || string(postType[1]) == "image" {
			match := mediaContentRegex.FindSubmatch(body)
			if len(match) < 2 {
				continue
			}

			if videoMedia, cleanup := h.processRedlibVideo(match[1], response); videoMedia != nil {
				return videoMedia, extractRedlibCaption(body), false, cleanup
			}

			if imageMedia, cleanup := h.processRedlibImage(match[1], response); imageMedia != nil {
				return imageMedia, extractRedlibCaption(body), false, cleanup
			}
		}

		if string(postType[1]) == "gallery" {
			match := galleryRegex.FindAllSubmatch(body, -1)

			if galleryMedia, cleanup := h.processRedlibGallery(match, response); galleryMedia != nil {
				return galleryMedia, extractRedlibCaption(body), false, cleanup
			}
		}

		slog.Info("Reddit getRedlibData: could not extract media, trying next",
			"post", postRef,
			"instance", instance,
			"postType", string(postType[1]))
	}

	return nil, "", false, nil
}

func (h *Handler) fetchRedlibInstance(targetURL, instance string) (*http.Response, error) {
	clients := getRedlibClients(instance)
	req, err := http.NewRequest("GET", targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("request build failed: %w", err)
	}
	for k, v := range downloader.GenericHeaders {
		req.Header.Set(k, v)
	}

	response, err := clients.page.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}

	if response == nil || response.Body == nil {
		return nil, fmt.Errorf("empty response body")
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		response.Body.Close()
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}
	response.Body.Close()

	h.client = clients.media

	if looksLikeBlockPage(string(body)) {
		challengeResp, err := solveAnubisChallengeForURL(targetURL, clients.page)
		if err != nil {
			return nil, fmt.Errorf("failed to solve Anubis challenge: %w", err)
		}

		body, err = io.ReadAll(challengeResp.Body)
		if err != nil {
			challengeResp.Body.Close()
			return nil, fmt.Errorf("failed to read solved response body: %w", err)
		}
		challengeResp.Body.Close()
	}

	newResp := &http.Response{
		StatusCode: response.StatusCode,
		Status:     response.Status,
		Header:     response.Header,
		Body:       io.NopCloser(bytes.NewReader(body)),
	}

	var reqURL *url.URL
	if response.Request != nil {
		reqURL = response.Request.URL
	}
	if reqURL == nil {
		reqURL, _ = url.Parse(instance)
	}
	newResp.Request = &http.Request{URL: reqURL}

	return newResp, nil
}

func buildMediaURL(response *http.Response, path string) string {
	raw := downloader.BuildAbsoluteURL(response.Request.URL, html.UnescapeString(path))
	return cleanupRegex.ReplaceAllString(raw, "")
}

func extractRedlibCaption(body []byte) string {
	var postAuthor, postSubreddit, postTitle string
	if match := postAuthorRegex.FindSubmatch(body); len(match) > 1 {
		postAuthor = html.UnescapeString(string(match[1]))
	}
	if match := postSubredditRegex.FindSubmatch(body); len(match) > 1 {
		postSubreddit = html.UnescapeString(string(match[1]))
	}
	if match := postTitleRegex.FindSubmatch(body); len(match) > 1 {
		postTitle = html.UnescapeString(string(match[1]))
	}

	if postTitle != "" {
		postTitle = strings.Join(strings.Fields(postTitle), " ")
	}

	return fmt.Sprintf("<b>%s — %s</b>:\n%s",
		html.EscapeString(postAuthor),
		html.EscapeString(postSubreddit),
		html.EscapeString(postTitle))
}

func (h *Handler) processRedlibVideo(content []byte, response *http.Response) ([]gotgbot.InputMedia, func()) {
	playlistMatch := playlistRegex.FindSubmatch(content)
	videoMatch := videoRegex.FindSubmatch(content)

	if len(playlistMatch) < 2 {
		return nil, nil
	}

	client := h.client
	if client == nil {
		jar, _ := cookiejar.New(nil)
		client = &http.Client{Jar: jar}
	}

	playlistURL := buildMediaURL(response, string(playlistMatch[1]))

	cleanups := make([]func(), 0, 2)

	if len(videoMatch) > 1 && string(videoMatch[1]) != "" {
		videoURL := buildMediaURL(response, string(videoMatch[1]))
		videoStream, cleanup, err := downloader.FetchStreamWithClient(videoURL, client, h.anubisSolver())
		if err != nil {
			slog.Info("Failed to download direct Redlib video, falling back to HLS",
				"Post", fmt.Sprintf("%s/%s", h.subreddit, h.postID),
				"Error", err.Error())
		} else {
			cleanups = append(cleanups, cleanup)

			var width, height int64
			if dimsMatch := videoDimsRegex.FindSubmatch(content); len(dimsMatch) >= 3 {
				if w, err := strconv.Atoi(string(dimsMatch[1])); err == nil {
					width = int64(w)
				}
				if h, err := strconv.Atoi(string(dimsMatch[2])); err == nil {
					height = int64(h)
				}
			}

			thumbnail := h.downloadThumbnail(content, response)
			filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Reddit_%s_%s", h.subreddit, h.postID))
			videoMedia := &gotgbot.InputMediaVideo{
				Media:             downloader.InputFileFromReader(filename, videoStream),
				SupportsStreaming: true,
				Width:             width,
				Height:            height,
			}
			if thumbnail != nil {
				videoMedia.Thumbnail = downloader.InputFileFromBytes(filename, thumbnail)
			}
			return []gotgbot.InputMedia{videoMedia}, downloader.CombineCleanups(cleanups...)
		}
	}

	videoTmpFile, videoCleanup, err := downloader.FetchM3U8ToFile(playlistURL, client, h.anubisSolver())
	if err != nil {
		slog.Info("Failed to download video from HLS", "Post", fmt.Sprintf("%s/%s", h.subreddit, h.postID), "Error", err.Error())
		return nil, nil
	}
	cleanups = append(cleanups, videoCleanup)
	finalFile := videoTmpFile

	audioPath, audioCleanup, err := downloadAudio(playlistURL, client, h.anubisSolver())
	if err != nil {
		slog.Warn("Reddit processRedlibVideo: audio unavailable, sending video without audio",
			"post", fmt.Sprintf("%s/%s", h.subreddit, h.postID),
			"error", err.Error())
	} else {
		mergedFile, mergeCleanup, mergeErr := downloader.MergeAudioVideoFiles(videoTmpFile.Name(), audioPath)
		if mergeErr != nil {
			downloader.CombineCleanups(videoCleanup, audioCleanup)()
			slog.Error("Failed to merge audio and video", "Post", fmt.Sprintf("%s/%s", h.subreddit, h.postID), "Error", mergeErr.Error())
			return nil, nil
		}
		finalFile = mergedFile
		cleanups = append(cleanups, audioCleanup, mergeCleanup)
	}

	var width, height int64
	if dimsMatch := videoDimsRegex.FindSubmatch(content); len(dimsMatch) >= 3 {
		if w, err := strconv.Atoi(string(dimsMatch[1])); err == nil {
			width = int64(w)
		}
		if h, err := strconv.Atoi(string(dimsMatch[2])); err == nil {
			height = int64(h)
		}
	}

	thumbnail := h.downloadThumbnail(content, response)

	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Reddit_%s_%s", h.subreddit, h.postID))
	videoMedia := &gotgbot.InputMediaVideo{
		Media:             downloader.InputFileFromReader(filename, finalFile),
		SupportsStreaming: true,
		Width:             width,
		Height:            height,
	}

	if thumbnail != nil {
		videoMedia.Thumbnail = downloader.InputFileFromBytes(filename, thumbnail)
	}
	return []gotgbot.InputMedia{videoMedia}, downloader.CombineCleanups(cleanups...)
}

func downloadAudio(playlistURL string, client *http.Client, anubisSolver downloader.AnubisSolver) (string, func(), error) {
	if playlistURL == "" {
		return "", nil, fmt.Errorf("empty playlist URL")
	}

	body, resp, err := downloader.FetchWithClientAndResponse(playlistURL, client, anubisSolver)
	if err != nil {
		return "", nil, fmt.Errorf("failed to fetch audio playlist: %w", err)
	}
	var baseURL *url.URL
	if resp != nil && resp.Request != nil && resp.Request.URL != nil {
		baseURL = resp.Request.URL
	} else {
		baseURL, _ = url.Parse(playlistURL)
	}

	playlist, listType, err := m3u8.DecodeFrom(bytes.NewReader(body), true)
	if err != nil {
		return "", nil, fmt.Errorf("failed to decode audio playlist: %w", err)
	}

	if listType == m3u8.MASTER {
		masterPlaylist := playlist.(*m3u8.MasterPlaylist)

		audioVariant := getFirstAudioAlternative(masterPlaylist)
		if audioVariant == nil || audioVariant.URI == "" {
			return "", nil, fmt.Errorf("no audio variant found in master playlist")
		}

		audioPlaylistURL := downloader.BuildAbsoluteURL(baseURL, audioVariant.URI)
		tmpFile, cleanup, err := downloader.FetchM3U8ToFile(audioPlaylistURL, client, anubisSolver)
		if err != nil {
			return "", nil, err
		}
		return tmpFile.Name(), cleanup, nil
	}

	if listType == m3u8.MEDIA {
		tmpFile, err := downloader.DownloadM3U8(bytes.NewReader(body), baseURL, client, anubisSolver)
		if err != nil {
			return "", nil, fmt.Errorf("failed to download audio segments: %w", err)
		}
		cleanup := func() {
			_ = tmpFile.Close()
			_ = os.Remove(tmpFile.Name())
		}
		return tmpFile.Name(), cleanup, nil
	}

	return "", nil, fmt.Errorf("unexpected playlist type for audio: %v", listType)
}

func getFirstAudioAlternative(playlist *m3u8.MasterPlaylist) *m3u8.Alternative {
	for _, variant := range playlist.Variants {
		for _, alt := range variant.Alternatives {
			if alt.Type == "AUDIO" && alt.URI != "" {
				return alt
			}
		}
	}

	for _, variant := range playlist.Variants {
		for _, alt := range variant.Alternatives {
			if alt.URI != "" {
				return alt
			}
		}
	}
	return nil
}

func thumbnailHTTPClient(client *http.Client) *http.Client {
	if client == nil {
		jar, _ := cookiejar.New(nil)
		return &http.Client{
			Jar:     jar,
			Timeout: redlibThumbnailTimeout,
		}
	}
	thumbClient := *client
	if thumbClient.Timeout == 0 || thumbClient.Timeout > redlibThumbnailTimeout {
		thumbClient.Timeout = redlibThumbnailTimeout
	}
	return &thumbClient
}

func isNonImageContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	if ct == "" {
		return false
	}
	return strings.HasPrefix(ct, "text/") ||
		ct == "application/json" ||
		ct == "application/xml" ||
		ct == "application/xhtml+xml"
}

func (h *Handler) downloadThumbnail(content []byte, response *http.Response) []byte {
	thumbMatch := thumbRegex.FindSubmatch(content)
	if len(thumbMatch) <= 1 {
		return nil
	}

	postRef := fmt.Sprintf("%s/%s", h.subreddit, h.postID)
	thumbnailURL := buildMediaURL(response, string(thumbMatch[1]))
	client := thumbnailHTTPClient(h.client)

	thumbnail, resp, err := downloader.FetchWithClientAndResponse(thumbnailURL, client, h.anubisSolver())
	if err != nil {
		slog.Info("Failed to download Reddit thumbnail",
			"post", postRef,
			"url", thumbnailURL,
			"error", err.Error())
		return nil
	}

	if resp != nil && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		slog.Info("Unexpected status downloading Reddit thumbnail",
			"post", postRef,
			"url", thumbnailURL,
			"status", resp.StatusCode)
		return nil
	}

	if len(thumbnail) == 0 {
		return nil
	}

	contentType := ""
	if resp != nil {
		contentType = resp.Header.Get("Content-Type")
	}
	if isNonImageContentType(contentType) {
		slog.Info("Skipping non-image Reddit thumbnail response",
			"post", postRef,
			"url", thumbnailURL,
			"content_type", contentType)
		return nil
	}

	resized, err := images.ResizeThumbnail(thumbnail)
	if err != nil {
		if contentType == "" {
			contentType = http.DetectContentType(thumbnail)
		}
		slog.Info("Failed to resize Reddit thumbnail",
			"post", postRef,
			"url", thumbnailURL,
			"content_type", contentType,
			"error", err.Error())
		return nil
	}

	return resized
}

func (h *Handler) processRedlibImage(content []byte, response *http.Response) ([]gotgbot.InputMedia, func()) {
	if imageMatch := imageRegex.FindSubmatch(content); len(imageMatch) > 1 {
		imageURL := buildMediaURL(response, string(imageMatch[1]))

		client := h.client
		if client == nil {
			jar, _ := cookiejar.New(nil)
			client = &http.Client{Jar: jar}
		}

		imageStream, cleanup, err := downloader.FetchStreamWithClient(imageURL, client, h.anubisSolver())
		if err != nil {
			slog.Info("Failed to download Redlib image", "Post", fmt.Sprintf("%s/%s", h.subreddit, h.postID), "Error", err.Error())
			return nil, nil
		}

		filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Reddit_%s_%s", h.subreddit, h.postID))
		return []gotgbot.InputMedia{&gotgbot.InputMediaPhoto{
			Media: downloader.InputFileFromReader(filename, imageStream),
		}}, cleanup
	}
	return nil, nil
}

func (h *Handler) processRedlibGallery(content [][][]byte, response *http.Response) ([]gotgbot.InputMedia, func()) {
	if len(content) < 1 {
		return nil, nil
	}

	mediaCount := len(content)
	mediaItems := make([]gotgbot.InputMedia, mediaCount)
	client := h.client
	if client == nil {
		jar, _ := cookiejar.New(nil)
		client = &http.Client{Jar: jar}
	}

	sem := make(chan struct{}, maxConcurrentGalleryDownloads)
	var failed atomic.Bool
	results := downloader.DownloadAllMedia(content, func(index int, galleryItem [][]byte) (gotgbot.InputMedia, func(), error) {
		if failed.Load() {
			return nil, nil, fmt.Errorf("gallery download aborted")
		}
		sem <- struct{}{}
		defer func() { <-sem }()
		if failed.Load() {
			return nil, nil, fmt.Errorf("gallery download aborted")
		}

		media := buildMediaURL(response, string(galleryItem[1]))

		file, cleanup, err := downloader.FetchStreamWithClient(media, client, h.anubisSolver())
		if err != nil {
			failed.Store(true)
			return nil, nil, err
		}

		filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Reddit_%d_%s_%s", index, h.subreddit, h.postID))
		return &gotgbot.InputMediaPhoto{
			Media: downloader.InputFileFromReader(filename, file),
		}, cleanup, nil
	})

	var collectedCleanups []func()
	var failedCount int
	var firstErr error
	for _, result := range results {
		if result.Err != nil {
			failedCount++
			if firstErr == nil {
				firstErr = result.Err
			}
			continue
		}
		mediaItems[result.Index] = result.Media
		collectedCleanups = append(collectedCleanups, result.Cleanup)
	}
	if failedCount > 0 {
		slog.Info("Failed to download media in Redlib gallery",
			"Post", fmt.Sprintf("%s/%s", h.subreddit, h.postID),
			"Failed", failedCount,
			"Total", mediaCount,
			"Error", firstErr.Error())
		downloader.CombineCleanups(collectedCleanups...)()
		return nil, nil
	}

	filtered := make([]gotgbot.InputMedia, 0, len(mediaItems))
	for _, item := range mediaItems {
		if item != nil {
			filtered = append(filtered, item)
		}
	}
	return filtered, downloader.CombineCleanups(collectedCleanups...)
}

func (h *Handler) getAPIData() *Data {
	response, err := httpclient.Request(fmt.Sprintf("https://www.reddit.com/r/%s/comments/%s/.json?raw_json=1", h.subreddit, h.postID), httpclient.RequestParams{
		Method:  "GET",
		Headers: downloader.GenericHeaders,
	})

	if err != nil || response == nil || response.Body == nil || response.StatusCode != http.StatusOK {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		response, err = httpclient.Request(fmt.Sprintf("https://api.reddit.com/api/info/?id=t3_%s", h.postID),
			httpclient.RequestParams{Method: "GET",
				Headers: downloader.GenericHeaders})
		if err != nil || response.Body == nil {
			return nil
		}
		defer response.Body.Close()

		var data KindData
		err = json.NewDecoder(response.Body).Decode(&data)
		if err != nil || len(data.Data.Children) == 0 {
			return nil
		}
		return &data.Data.Children[0].Data
	}
	defer response.Body.Close()

	var data RedditPost
	err = json.NewDecoder(response.Body).Decode(&data)
	if err != nil || len(data) == 0 || len(data[0].Data.Children) == 0 {
		return nil
	}

	return &data[0].Data.Children[0].Data
}

func (h *Handler) processAPIMedia(data *Data) ([]gotgbot.InputMedia, func(), error) {
	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-Reddit_%s_%s", h.subreddit, h.postID))
	cleanups := make([]func(), 0, 4)
	if data.IsVideo {
		video, cleanup, err := downloader.FetchStreamFromURL(data.Media.RedditVideo.FallbackURL)
		if err != nil {
			slog.Error("Failed to download video",
				"Error", err.Error())
			return nil, nil, err
		}
		cleanups = append(cleanups, cleanup)

		videoMedia := &gotgbot.InputMediaVideo{
			Media:             downloader.InputFileFromReader(filename, video),
			Width:             int64(data.Media.RedditVideo.Width),
			Height:            int64(data.Media.RedditVideo.Height),
			SupportsStreaming: true,
		}

		if len(data.Preview.Images) > 0 && data.Preview.Images[0] != nil && data.Preview.Images[0].Source.URL != "" {
			thumbnailURL := normalizeRedditMediaURL(data.Preview.Images[0].Source.URL)
			if thumbnail, err := downloader.FetchBytesFromURL(thumbnailURL); err != nil {
				slog.Info("Failed to download Reddit API thumbnail",
					"post", fmt.Sprintf("%s/%s", h.subreddit, h.postID),
					"error", err.Error())
			} else if resized, err := images.ResizeThumbnail(thumbnail); err != nil {
				slog.Info("Failed to resize Reddit API thumbnail",
					"post", fmt.Sprintf("%s/%s", h.subreddit, h.postID),
					"error", err.Error())
			} else {
				videoMedia.Thumbnail = downloader.InputFileFromBytes(filename, resized)
			}
		}

		return []gotgbot.InputMedia{videoMedia}, downloader.CombineCleanups(cleanups...), nil
	}

	if data.MediaMetadata != nil {
		mediaIDs := make([]string, len(data.GalleryData.Items))
		for i, item := range data.GalleryData.Items {
			mediaIDs[i] = item.MediaID
		}

		mediaCount := len(mediaIDs)
		mediaItems := make([]gotgbot.InputMedia, mediaCount)
		var collectedCleanups []func()
		var hadError bool

		results := downloader.DownloadAllMedia(mediaIDs, func(_ int, mediaID string) (gotgbot.InputMedia, func(), error) {
			media, exists := (*data.MediaMetadata)[mediaID]
			if !exists {
				return nil, nil, fmt.Errorf("media metadata not found for media_id=%s", mediaID)
			}

			if !strings.EqualFold(media.E, "Image") {
				return nil, nil, nil
			}

			mediaURL := normalizeRedditMediaURL(media.S.U)
			if mediaURL == "" {
				return nil, nil, fmt.Errorf("empty media url for media_id=%s", mediaID)
			}

			file, cleanup, err := downloader.FetchStreamFromURL(mediaURL)
			if err != nil {
				return nil, nil, fmt.Errorf("media_id=%s url=%s: %w", mediaID, mediaURL, err)
			}

			return &gotgbot.InputMediaPhoto{
				Media: downloader.InputFileFromReader(filename, file),
			}, cleanup, nil
		})

		for _, result := range results {
			if result.Err != nil {
				slog.Error("Failed to download media in gallery",
					"Error", result.Err.Error())
				hadError = true
				continue
			}
			if result.Media == nil {
				continue
			}
			mediaItems[result.Index] = result.Media
			collectedCleanups = append(collectedCleanups, result.Cleanup)
		}
		if hadError {
			downloader.CombineCleanups(collectedCleanups...)()
			return nil, nil, fmt.Errorf("failed to download one or more gallery media")
		}

		filteredMedia := make([]gotgbot.InputMedia, 0, len(mediaItems))
		for _, media := range mediaItems {
			if media != nil {
				filteredMedia = append(filteredMedia, media)
			}
		}
		if len(filteredMedia) == 0 {
			return nil, nil, nil
		}

		return filteredMedia, downloader.CombineCleanups(collectedCleanups...), nil
	}

	if data.IsRedditMediaDomain && data.Domain == "i.redd.it" {
		image, cleanup, err := downloader.FetchStreamFromURL(data.URL)
		if err != nil {
			slog.Error("Failed to download image",
				"Error", err.Error())
			return nil, nil, err
		}

		return []gotgbot.InputMedia{&gotgbot.InputMediaPhoto{
			Media: downloader.InputFileFromReader(filename, image),
		}}, cleanup, nil
	}

	return nil, nil, nil
}

func (h *Handler) processAPICaption(data *Data) string {
	author := html.UnescapeString(data.Author)
	subreddit := html.UnescapeString(data.SubredditNamePrefixed)
	title := html.UnescapeString(data.Title)

	return fmt.Sprintf("<b>%s — %s</b>: %s",
		html.EscapeString(subreddit),
		html.EscapeString(author),
		html.EscapeString(title))
}

func normalizeRedditMediaURL(rawURL string) string {
	mediaURL := strings.TrimSpace(html.UnescapeString(rawURL))
	if mediaURL == "" {
		return ""
	}

	if strings.HasPrefix(mediaURL, "//") {
		mediaURL = "https:" + mediaURL
	}

	if strings.HasPrefix(mediaURL, "/") {
		mediaURL = "https://www.reddit.com" + mediaURL
	}

	return cleanupRegex.ReplaceAllString(mediaURL, "")
}
