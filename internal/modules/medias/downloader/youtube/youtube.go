// Package youtube implements a YouTube media downloader.
package youtube

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/ruizlenato/youtubedl"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	maxRetries         = 5
	maxStreamRetries   = 3
	retryDelay         = 2 * time.Second
	maxRetryDelay      = 30 * time.Second
	clientCacheTTL     = 5 * time.Minute
	proxyRetryCooldown = 2 * time.Minute
)

var (
	ytPrimaryProfiles  = []string{"VISIONOS"}
	ytDirectProfiles   = []string{"VISIONOS"}
	ytFallbackProfiles = []string{"IOS", "ANDROID"}
)

var (
	ytClientMu        sync.Mutex
	cachedYTClient    *youtubedl.Client
	cachedYTClientExp time.Time
	proxyHTTPClients  = make(map[string]*http.Client)
	proxyCooldowns    downloader.CooldownTracker
)

func getVideoFormat(video *youtubedl.Video, itag int) (*youtubedl.Format, error) {
	formats := video.Formats.Itag(itag)
	if len(formats) == 0 {
		return nil, fmt.Errorf("%w: invalid itag", downloader.ErrUnsupportedMedia)
	}

	formatsWithAudio := formats.WithAudioChannels()
	if len(formatsWithAudio) > 0 {
		for _, format := range formats.WithAudioChannels() {
			audioTrack := &format.AudioTrack
			if (*audioTrack) != nil && (*audioTrack).AudioIsDefault {
				return &format, nil
			}
		}
		return &formatsWithAudio[0], nil
	}

	return &formats[0], nil
}

func GetAudioFormat(video *youtubedl.Video) (*youtubedl.Format, error) {
	if format, err := getVideoFormat(video, 140); err == nil {
		return format, nil
	}
	audioFormats := video.Formats.WithAudioChannels().Type("audio/mp4")
	if len(audioFormats) == 0 {
		audioFormats = video.Formats.WithAudioChannels()
	}
	if len(audioFormats) == 0 {
		return nil, fmt.Errorf("%w: no audio format available", downloader.ErrUnsupportedMedia)
	}
	for i := range audioFormats {
		if audioFormats[i].AudioTrack != nil && audioFormats[i].AudioTrack.AudioIsDefault {
			return &audioFormats[i], nil
		}
	}
	return &audioFormats[0], nil
}

func createDirectYoutubeClient() (*youtubedl.Client, error) {
	httpClient := &http.Client{
		Transport: &http.Transport{
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
		},
		Timeout: 120 * time.Second,
	}
	return youtubedl.New(youtubedl.WithHTTPClient(httpClient))
}

func getOrCreateProxyHTTPClient(proxy string) (*http.Client, error) {
	ytClientMu.Lock()
	if client, exists := proxyHTTPClients[proxy]; exists {
		ytClientMu.Unlock()
		return client, nil
	}
	ytClientMu.Unlock()

	proxyURL, err := url.Parse(proxy)
	if err != nil {
		return nil, err
	}

	client := &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyURL(proxyURL),
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
		},
		Timeout: 120 * time.Second,
	}

	ytClientMu.Lock()
	if existing, exists := proxyHTTPClients[proxy]; exists {
		ytClientMu.Unlock()
		return existing, nil
	}
	proxyHTTPClients[proxy] = client
	ytClientMu.Unlock()
	return client, nil
}

func storeCachedYoutubeClient(client *youtubedl.Client) {
	ytClientMu.Lock()
	cachedYTClient = client
	cachedYTClientExp = time.Now().Add(clientCacheTTL)
	ytClientMu.Unlock()
}

func invalidateYoutubeClient() {
	ytClientMu.Lock()
	cachedYTClient = nil
	cachedYTClientExp = time.Time{}
	ytClientMu.Unlock()
}

func ConfigureYoutubeClient() *youtubedl.Client {
	ytClientMu.Lock()
	if cachedYTClient != nil && time.Now().Before(cachedYTClientExp) {
		client := cachedYTClient
		ytClientMu.Unlock()
		return client
	}
	ytClientMu.Unlock()

	if len(config.Socks5Proxies) == 0 {
		ytClient, err := youtubedl.New()
		if err != nil {
			slog.Error("Couldn't create youtube-dl client", "Error", err.Error())
			return nil
		}
		storeCachedYoutubeClient(ytClient)
		return ytClient
	}

	var lastErr error
	for index, proxy := range config.Socks5Proxies {
		if proxyCooldowns.Active(proxy) {
			continue
		}

		httpClient, parseErr := getOrCreateProxyHTTPClient(proxy)
		if parseErr != nil {
			slog.Error("Couldn't parse proxy URL", "Proxy", proxy, "Index", index, "Error", parseErr.Error())
			proxyCooldowns.Set(proxy, proxyRetryCooldown)
			lastErr = parseErr
			continue
		}

		ytClient, err := httpclient.RetryWithBackoff(
			func() (*youtubedl.Client, error) {
				return youtubedl.New(youtubedl.WithHTTPClient(httpClient))
			},
			maxRetries,
			retryDelay,
			maxRetryDelay,
			2,
		)
		if err != nil {
			slog.Warn("Couldn't create youtube-dl client with proxy, trying next proxy",
				"Proxy", proxy,
				"Index", index,
				"Error", err.Error())
			proxyCooldowns.Set(proxy, proxyRetryCooldown)
			lastErr = err
			continue
		}

		storeCachedYoutubeClient(ytClient)
		return ytClient
	}

	if lastErr != nil {
		slog.Error("Couldn't create youtube-dl client with configured proxies", "Error", lastErr.Error())
	}

	slog.Warn("Falling back to direct YouTube client without proxy")
	ytClient, err := youtubedl.New()
	if err != nil {
		slog.Error("Couldn't create direct youtube-dl client", "Error", err.Error())
		return nil
	}

	storeCachedYoutubeClient(ytClient)
	return ytClient
}

func isNonRetryableStreamError(err error) bool {
	if err == nil {
		return false
	}
	var diskErr *downloader.DiskSpaceError
	var sizeErr *downloader.FileTooLargeError
	if errors.As(err, &diskErr) || errors.As(err, &sizeErr) || errors.Is(err, context.Canceled) {
		return true
	}
	var statusErr youtubedl.ErrUnexpectedStatusCode
	if errors.As(err, &statusErr) {
		code := int(statusErr)
		return code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusNotFound || code == http.StatusGone
	}
	return false
}

func downloadStreamToFile(youtubeClient *youtubedl.Client, video *youtubedl.Video, format *youtubedl.Format) (*os.File, func(), error) {
	if youtubeClient == nil {
		return downloadInvidiousFormat(video, format)
	}

	if format.ContentLength > 0 {
		if format.ContentLength > downloader.MaxBigVideoSize {
			return nil, nil, downloader.NewFileTooLargeError(format.ContentLength, downloader.MaxBigVideoSize)
		}
		if err := downloader.CheckDiskSpace(format.ContentLength); err != nil {
			return nil, nil, err
		}
	}

	var lastErr error
	delay := retryDelay
	ctx := lifecycle.ShutdownContext()
	for attempt := 0; attempt < maxStreamRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		attemptCtx, cancel := context.WithCancel(ctx)
		stream, size, err := youtubeClient.GetStreamContext(attemptCtx, video, format)
		if err == nil {
			file, cleanup, spoolErr := downloader.SpoolMediaStream(attemptCtx, stream, size)
			if spoolErr == nil {
				cancel()
				return file, cleanup, nil
			}
			err = spoolErr
		}
		cancel()

		lastErr = err
		if isNonRetryableStreamError(err) {
			break
		}

		if attempt < maxStreamRetries-1 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, nil, ctx.Err()
			case <-timer.C:
			}
			delay *= 2
			if delay > maxRetryDelay {
				delay = maxRetryDelay
			}
		}
	}

	var diskErr *downloader.DiskSpaceError
	if errors.As(lastErr, &diskErr) {
		return nil, nil, lastErr
	}
	return nil, nil, fmt.Errorf("YouTube — Failed after max retries: %w", lastErr)
}

func downloadAndMerge(youtubeClient *youtubedl.Client, video *youtubedl.Video, videoFormat, audioFormat *youtubedl.Format) (*os.File, func(), error) {
	var (
		videoTmp, audioTmp         *os.File
		videoCleanup, audioCleanup func()
		videoErr, audioErr         error
		wg                         sync.WaitGroup
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		videoTmp, videoCleanup, videoErr = downloadStreamToFile(youtubeClient, video, videoFormat)
	}()
	go func() {
		defer wg.Done()
		audioTmp, audioCleanup, audioErr = downloadStreamToFile(youtubeClient, video, audioFormat)
	}()
	wg.Wait()

	if videoErr != nil || audioErr != nil {
		if videoCleanup != nil {
			videoCleanup()
		}
		if audioCleanup != nil {
			audioCleanup()
		}
		return nil, nil, errors.Join(videoErr, audioErr)
	}

	mergedFile, mergedCleanup, err := downloader.MergeAudioVideoFiles(videoTmp.Name(), audioTmp.Name())
	videoCleanup()
	audioCleanup()
	if err != nil {
		return nil, nil, err
	}
	return mergedFile, mergedCleanup, nil
}

func IsAgeRestrictedError(err error) bool {
	if err == nil || errors.Is(err, youtubedl.ErrLoginRequired) {
		return false
	}
	var playErr *youtubedl.ErrPlayabiltyStatus
	if errors.As(err, &playErr) {
		switch playErr.Status {
		case "AGE_CHECK_REQUIRED", "AGE_VERIFICATION_REQUIRED", "AGE_RESTRICTED":
			return true
		}
	}
	msg := playabilityReason(err)
	return strings.Contains(msg, "confirm your age") || strings.Contains(msg, "verify your age") ||
		strings.Contains(msg, "age restriction") || strings.Contains(msg, "age-restricted")
}

func IsGeoBlockedError(err error) bool {
	if err == nil {
		return false
	}
	msg := playabilityReason(err)
	return strings.Contains(msg, "not made this video available in your country") ||
		strings.Contains(msg, "not available in your country")
}

func IsUnavailableError(err error) bool {
	if err == nil || errors.Is(err, youtubedl.ErrLoginRequired) || IsAgeRestrictedError(err) || IsGeoBlockedError(err) || isBotCheckError(err) {
		return false
	}
	if isPrivateVideoError(err) {
		return true
	}
	msg := playabilityReason(err)
	if strings.Contains(msg, "try again") || strings.Contains(msg, "temporarily unavailable") {
		return false
	}
	return strings.HasPrefix(msg, "video unavailable") || strings.HasPrefix(msg, "this video is unavailable") ||
		strings.HasPrefix(msg, "this video is no longer available") || strings.HasPrefix(msg, "this video has been removed") ||
		strings.HasPrefix(msg, "this video does not exist")
}

func playabilityReason(err error) string {
	var playErr *youtubedl.ErrPlayabiltyStatus
	if errors.As(err, &playErr) {
		return strings.ToLower(strings.TrimSpace(playErr.Reason))
	}
	return strings.ToLower(strings.TrimSpace(err.Error()))
}

func isPrivateVideoError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, youtubedl.ErrVideoPrivate) || errors.Is(err, downloader.ErrPrivateMedia) {
		return true
	}
	msg := playabilityReason(err)
	return msg == "private video" || msg == "private video." || msg == "this video is private" || strings.HasPrefix(msg, "this video is private.")
}

func shouldTryDirectVideo(err error) bool {
	var playErr *youtubedl.ErrPlayabiltyStatus
	return isBotCheckError(err) || IsGeoBlockedError(err) || IsUnavailableError(err) ||
		(errors.As(err, &playErr) && (playErr.Status == "UNPLAYABLE" || playErr.Status == "ERROR"))
}

func isTerminalVideoRestriction(err error) bool {
	return isPrivateVideoError(err) || IsAgeRestrictedError(err)
}

func isBotCheckError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, youtubedl.ErrBotCheck) {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "not a bot")
}

func fetchVideoAcrossClients(videoURL string, getClient func(fresh bool) (*youtubedl.Client, error), profiles []string) (*youtubedl.Video, *youtubedl.Client, error) {
	var (
		lastVideo  *youtubedl.Video
		lastClient *youtubedl.Client
		lastErr    error
	)

	for i, profile := range profiles {
		ytClient, err := getClient(i > 0)
		if err != nil || ytClient == nil {
			if err != nil {
				lastErr = err
			} else {
				lastErr = errors.New("YouTube client unavailable")
			}
			continue
		}

		video, err := ytClient.GetVideo(videoURL, youtubedl.WithClient(profile))
		if err == nil {
			return video, ytClient, nil
		}

		lastVideo, lastClient, lastErr = video, ytClient, err
		if isBotCheckError(err) {
			slog.Info("YouTube bot check triggered, retrying with fallback client", "URL", videoURL, "Client", profile)
			continue
		}
		return video, ytClient, err
	}

	return lastVideo, lastClient, lastErr
}

func getVideoWithProfiles(videoURL string, primaryProfiles, directProfiles []string) (*youtubedl.Video, *youtubedl.Client, error) {
	primaryClientFn := func(fresh bool) (*youtubedl.Client, error) {
		if fresh {
			invalidateYoutubeClient()
		}
		c := ConfigureYoutubeClient()
		if c == nil {
			return nil, errors.New("YouTube client unavailable")
		}
		return c, nil
	}

	video, ytClient, err := fetchVideoAcrossClients(videoURL, primaryClientFn, primaryProfiles)
	if err == nil || isTerminalVideoRestriction(err) {
		return video, ytClient, err
	}

	if len(config.Socks5Proxies) > 0 && shouldTryDirectVideo(err) {
		invalidateYoutubeClient()
		slog.Info("Retrying YouTube video via direct connection", "URL", videoURL, "Reason", err.Error())
		directClientFailed := false
		directVideo, directClient, directErr := fetchVideoAcrossClients(videoURL, func(_ bool) (*youtubedl.Client, error) {
			client, err := createDirectYoutubeClient()
			directClientFailed = directClientFailed || err != nil || client == nil
			return client, err
		}, directProfiles)
		if directErr == nil || isTerminalVideoRestriction(directErr) {
			return directVideo, directClient, directErr
		}
		if isBotCheckError(directErr) || IsGeoBlockedError(directErr) {
			if invidiousVideo, invidiousErr := fetchInvidiousVideoByURL(videoURL); invidiousErr == nil {
				return invidiousVideo, nil, nil
			}
		}
		if isBotCheckError(directErr) && (directClientFailed || !slices.Equal(directProfiles, ytFallbackProfiles)) {
			fbVideo, fbClient, fbErr := fetchVideoAcrossClients(videoURL, func(_ bool) (*youtubedl.Client, error) {
				return createDirectYoutubeClient()
			}, ytFallbackProfiles)
			if fbErr == nil || isTerminalVideoRestriction(fbErr) {
				return fbVideo, fbClient, fbErr
			}
		}
		if IsGeoBlockedError(err) && isBotCheckError(directErr) {
			return video, ytClient, err
		}
		return directVideo, directClient, directErr
	}

	if isBotCheckError(err) {
		if invidiousVideo, invidiousErr := fetchInvidiousVideoByURL(videoURL); invidiousErr == nil {
			return invidiousVideo, nil, nil
		}
		fbVideo, fbClient, fbErr := fetchVideoAcrossClients(videoURL, primaryClientFn, ytFallbackProfiles)
		if fbErr == nil || isTerminalVideoRestriction(fbErr) {
			return fbVideo, fbClient, fbErr
		}
	}

	return video, ytClient, err
}

func GetVideo(videoURL string) (*youtubedl.Video, *youtubedl.Client, error) {
	return getVideoWithProfiles(videoURL, ytPrimaryProfiles, ytDirectProfiles)
}

func getFallbackVideo(videoURL string) (*youtubedl.Video, *youtubedl.Client, error) {
	invalidateYoutubeClient()
	if len(config.Socks5Proxies) > 0 {
		video, ytClient, err := fetchVideoAcrossClients(videoURL, func(_ bool) (*youtubedl.Client, error) {
			return createDirectYoutubeClient()
		}, ytDirectProfiles)
		if err == nil || isTerminalVideoRestriction(err) {
			return video, ytClient, err
		}
	}
	return getVideoWithProfiles(videoURL, ytDirectProfiles, ytFallbackProfiles)
}

func canRefreshVideo(err error) bool {
	switch downloader.ClassifyMediaError(err) {
	case downloader.MediaErrorDiskSpace, downloader.MediaErrorTooLarge, downloader.MediaErrorCanceled:
		return false
	default:
		return true
	}
}

func Downloader(callbackData []string) (*os.File, func(), *youtubedl.Video, error) {
	video, youtubeClient, err := GetVideo(callbackData[1])
	if err != nil {
		return nil, nil, video, err
	}

	itag, _ := strconv.Atoi(callbackData[2])
	format, err := getVideoFormat(video, itag)
	if err != nil {
		return nil, nil, video, err
	}

	if callbackData[0] == "_vid" {
		audioFormat, err := GetAudioFormat(video)
		if err != nil {
			return nil, nil, video, err
		}
		mergedFile, mergedCleanup, err := downloadAndMerge(youtubeClient, video, format, audioFormat)
		if err != nil {
			if canRefreshVideo(err) {
				if fbVideo, fbClient, fbErr := getFallbackVideo(callbackData[1]); fbErr == nil {
					if fbFormat, fErr := getVideoFormat(fbVideo, itag); fErr == nil {
						if fbAudio, aErr := GetAudioFormat(fbVideo); aErr == nil {
							if retryFile, retryCleanup, retryErr := downloadAndMerge(fbClient, fbVideo, fbFormat, fbAudio); retryErr == nil {
								return retryFile, retryCleanup, fbVideo, nil
							}
						}
					}
				}
			}
			slog.Error("Couldn't download and merge YouTube video",
				"VideoID", video.ID,
				"Error", err.Error())
			return nil, nil, video, err
		}
		return mergedFile, mergedCleanup, video, nil
	}

	mediaFile, cleanup, err := downloadStreamToFile(youtubeClient, video, format)
	if err != nil {
		if canRefreshVideo(err) {
			if fbVideo, fbClient, fbErr := getFallbackVideo(callbackData[1]); fbErr == nil {
				if fbFormat, fErr := getVideoFormat(fbVideo, itag); fErr == nil {
					if retryFile, retryCleanup, retryErr := downloadStreamToFile(fbClient, fbVideo, fbFormat); retryErr == nil {
						return retryFile, retryCleanup, fbVideo, nil
					}
				}
			}
		}
		slog.Error("Could't download audio, all attempts failed",
			"VideoID", video.ID,
			"Error", err.Error())
		return nil, nil, video, err
	}

	return mediaFile, cleanup, video, nil
}

func GetBestQualityVideoStream(formats []youtubedl.Format) *youtubedl.Format {
	var bestFormat youtubedl.Format
	var maxBitrate int

	isDesiredQuality := func(qualityLabel string) bool {
		supportedQualities := []string{"1080p", "720p", "480p", "360p", "240p", "144p"}
		for _, supported := range supportedQualities {
			if strings.Contains(qualityLabel, supported) {
				return true
			}
		}
		return false
	}

	for _, format := range formats {
		if format.Bitrate > maxBitrate && isDesiredQuality(format.QualityLabel) {
			maxBitrate = format.Bitrate
			bestFormat = format
		}
	}

	return &bestFormat
}

func ThumbnailURL(video *youtubedl.Video) string {
	if video == nil {
		return ""
	}

	bestURL := ""
	bestArea := uint(0)

	for _, thumbnail := range video.Thumbnails {
		if thumbnail.URL == "" || thumbnail.Width == 0 || thumbnail.Height == 0 {
			continue
		}
		if thumbnail.Width > 320 || thumbnail.Height > 320 {
			continue
		}

		if area := thumbnail.Width * thumbnail.Height; area > bestArea {
			bestArea = area
			bestURL = thumbnail.URL
		}
	}

	if bestURL == "" {
		return fmt.Sprintf("https://i.ytimg.com/vi/%s/mqdefault.jpg", video.ID)
	}

	return bestURL
}

func Handle(videoURL string, _ downloader.Options) downloader.PostInfo {
	videoID, idErr := youtubedl.ExtractVideoID(videoURL)
	if idErr == nil {
		if postInfo, found, err := downloader.GetMediaCache(downloader.NewMediaCacheKey(downloader.CacheYouTube, videoID)); err == nil && found {
			return postInfo
		}
	}

	video, youtubeClient, err := GetVideo(videoURL)
	if err != nil {
		return VideoLookupFailure(videoURL, err)
	}

	key := downloader.NewMediaCacheKey(downloader.CacheYouTube, video.ID)
	if postInfo, found, err := downloader.GetMediaCache(key); err == nil && found {
		return postInfo
	}

	videoStream := GetBestQualityVideoStream(video.Formats.Type("video/mp4"))
	format, err := getVideoFormat(video, videoStream.ItagNo)
	if err != nil {
		return downloader.NewErrorPostInfo(video.ID, err)
	}

	audioFormat, err := GetAudioFormat(video)
	if err != nil {
		slog.Error("Couldn't get audio format",
			"URL", videoURL,
			"Error", err.Error())
		return downloader.NewErrorPostInfo(video.ID, err)
	}

	mergedFile, mergedCleanup, err := downloadAndMerge(youtubeClient, video, format, audioFormat)
	if err != nil {
		if canRefreshVideo(err) {
			if fbVideo, fbClient, fbErr := getFallbackVideo(videoURL); fbErr == nil {
				fbStream := GetBestQualityVideoStream(fbVideo.Formats.Type("video/mp4"))
				if fbFormat, fErr := getVideoFormat(fbVideo, fbStream.ItagNo); fErr == nil {
					if fbAudio, aErr := GetAudioFormat(fbVideo); aErr == nil {
						if retryFile, retryCleanup, retryErr := downloadAndMerge(fbClient, fbVideo, fbFormat, fbAudio); retryErr == nil {
							video, format, mergedFile, mergedCleanup, err = fbVideo, fbFormat, retryFile, retryCleanup, nil
						}
					}
				}
			}
		}
	}
	if err != nil {
		slog.Error("Couldn't download and merge YouTube video",
			"URL", videoURL,
			"VideoID", video.ID,
			"Error", err.Error())
		return youtubeErrorPost(videoURL, video.ID, err)
	}

	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-YouTube_%s_%s.mp4", video.Author, video.Title))
	return downloader.NewMediaCacheKey(downloader.CacheYouTube, video.ID).Bind(downloader.NewMediaPostInfo(downloader.PostInfo{
		ID: video.ID,
		Medias: []gotgbot.InputMedia{&gotgbot.InputMediaVideo{
			Media:             downloader.InputFileFromReader(filename, mergedFile),
			Width:             int64(format.Width),
			Height:            int64(format.Height),
			SupportsStreaming: true,
		}},
		Caption: fmt.Sprintf("<b>%s:</b> %s", html.EscapeString(video.Author), html.EscapeString(video.Title)),
		Cleanup: mergedCleanup,
	}, false))
}

func VideoLookupFailure(videoURL string, err error) downloader.PostInfo {
	videoID, idErr := youtubedl.ExtractVideoID(videoURL)
	if idErr != nil {
		return downloader.NewErrorPostInfo("", errors.Join(idErr, downloader.ErrUnsupportedMedia))
	}
	switch {
	case isPrivateVideoError(err):
		return downloader.NewErrorPostInfo(videoID, errors.Join(err, downloader.ErrPrivateMedia))
	case IsAgeRestrictedError(err):
		return downloader.PostInfo{ID: videoID, Status: downloader.PostUnavailable, UnavailableReason: "age-restricted", Err: err}
	case IsGeoBlockedError(err):
		return downloader.PostInfo{ID: videoID, Status: downloader.PostUnavailable, UnavailableReason: "geoblocked", Err: err}
	case IsUnavailableError(err):
		return downloader.PostInfo{ID: videoID, Status: downloader.PostUnavailable, Err: err}
	default:
		return youtubeErrorPost(videoURL, videoID, err)
	}
}

func youtubeErrorPost(videoURL, videoID string, err error) downloader.PostInfo {
	var status youtubedl.ErrUnexpectedStatusCode
	if errors.As(err, &status) {
		err = errors.Join(err, &downloader.HTTPStatusError{Code: int(status), URL: videoURL})
	}
	return downloader.NewErrorPostInfo(videoID, err)
}
