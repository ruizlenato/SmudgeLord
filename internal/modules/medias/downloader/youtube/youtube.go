// Package youtube implements a YouTube media downloader.
package youtube

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/ruizlenato/youtubedl"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	maxRetries         = 5
	retryDelay         = 2 * time.Second
	maxRetryDelay      = 30 * time.Second
	clientCacheTTL     = 5 * time.Minute
	proxyRetryCooldown = 2 * time.Minute
)

var (
	ytClientMu        sync.Mutex
	cachedYTClient    *youtubedl.Client
	cachedYTClientExp time.Time
	proxyHTTPClients  = make(map[string]*http.Client)
	failedProxyUntil  = make(map[string]time.Time)
)

func getVideoFormat(video *youtubedl.Video, itag int) (*youtubedl.Format, error) {
	formats := video.Formats.Itag(itag)
	if len(formats) == 0 {
		return nil, errors.New("invalid itag")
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

func isProxyInCooldown(proxy string) bool {
	ytClientMu.Lock()
	defer ytClientMu.Unlock()
	until, exists := failedProxyUntil[proxy]
	if !exists {
		return false
	}
	if time.Now().After(until) {
		delete(failedProxyUntil, proxy)
		return false
	}
	return true
}

func markProxyFailed(proxy string) {
	ytClientMu.Lock()
	failedProxyUntil[proxy] = time.Now().Add(proxyRetryCooldown)
	ytClientMu.Unlock()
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
		if isProxyInCooldown(proxy) {
			continue
		}

		httpClient, parseErr := getOrCreateProxyHTTPClient(proxy)
		if parseErr != nil {
			slog.Error("Couldn't parse proxy URL", "Proxy", proxy, "Index", index, "Error", parseErr.Error())
			markProxyFailed(proxy)
			lastErr = parseErr
			continue
		}

		ytClient, err := utils.RetryWithBackoff(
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
			markProxyFailed(proxy)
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

func downloadStreamToFile(youtubeClient *youtubedl.Client, video *youtubedl.Video, format *youtubedl.Format) (*os.File, func(), error) {
	if format.ContentLength > 0 {
		if err := downloader.CheckDiskSpace(format.ContentLength); err != nil {
			return nil, nil, err
		}
	}

	type spooledStream struct {
		file    *os.File
		cleanup func()
	}

	result, err := utils.RetryWithBackoff(
		func() (spooledStream, error) {
			stream, size, err := youtubeClient.GetStream(video, format)
			if err != nil {
				return spooledStream{}, err
			}
			if size > 0 {
				if err := downloader.CheckDiskSpace(size); err != nil {
					stream.Close()
					return spooledStream{}, err
				}
			}

			file, cleanup, err := downloader.SpoolToTempFile(stream)
			if err != nil {
				return spooledStream{}, err
			}
			return spooledStream{file: file, cleanup: cleanup}, nil
		},
		maxRetries,
		retryDelay,
		maxRetryDelay,
		2,
	)

	if err != nil {
		var diskErr *downloader.DiskSpaceError
		if errors.As(err, &diskErr) {
			return nil, nil, err
		}
		return nil, nil, errors.New("YouTube — Failed after max retries")
	}
	return result.file, result.cleanup, nil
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
		if videoErr != nil {
			return nil, nil, videoErr
		}
		return nil, nil, audioErr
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
	if err == nil {
		return false
	}
	if errors.Is(err, youtubedl.ErrLoginRequired) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "confirm your age") || strings.Contains(msg, "age restriction")
}

func isBotCheckError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "not a bot")
}

func GetVideo(videoURL string) (*youtubedl.Video, *youtubedl.Client, error) {
	for attempt := 0; attempt < 2; attempt++ {
		youtubeClient := ConfigureYoutubeClient()
		if youtubeClient == nil {
			return nil, nil, errors.New("YouTube client unavailable")
		}
		video, err := youtubeClient.GetVideo(videoURL)
		if err == nil {
			return video, youtubeClient, nil
		}
		if IsAgeRestrictedError(err) {
			return video, youtubeClient, err
		}
		invalidateYoutubeClient()
		if attempt == 0 && isBotCheckError(err) {
			slog.Info("YouTube bot check triggered, retrying with fresh session", "URL", videoURL)
			continue
		}
		return video, youtubeClient, err
	}
	return nil, nil, errors.New("YouTube client unavailable")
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
		audioFormat, err := getVideoFormat(video, 140)
		if err != nil {
			return nil, nil, video, err
		}
		mergedFile, mergedCleanup, err := downloadAndMerge(youtubeClient, video, format, audioFormat)
		if err != nil {
			slog.Error("Couldn't download and merge YouTube video",
				"Error", err.Error())
			return nil, nil, video, err
		}
		return mergedFile, mergedCleanup, video, nil
	}

	mediaFile, cleanup, err := downloadStreamToFile(youtubeClient, video, format)
	if err != nil {
		slog.Error("Could't download audio, all attempts failed",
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

func Handle(videoURL string, _ downloader.Options) downloader.PostInfo {
	videoID, idErr := youtubedl.ExtractVideoID(videoURL)
	if idErr == nil {
		if postInfo, err := downloader.GetMediaCache(videoID); err == nil {
			return postInfo
		}
	}

	video, youtubeClient, err := GetVideo(videoURL)
	if err != nil {
		if IsAgeRestrictedError(err) {
			slog.Info("Age restricted YouTube video", "URL", videoURL)
			return downloader.NewUnavailablePostInfoWithReason(videoID, "age-restricted")
		}
		slog.Error("Couldn't get video",
			"URL", videoURL,
			"Error", err.Error())
		return downloader.PostInfo{}
	}

	if postInfo, err := downloader.GetMediaCache(video.ID); err == nil {
		return postInfo
	}

	videoStream := GetBestQualityVideoStream(video.Formats.Type("video/mp4"))

	format, err := getVideoFormat(video, videoStream.ItagNo)
	if err != nil {
		return downloader.PostInfo{}
	}

	audioFormat, err := getVideoFormat(video, 140)
	if err != nil {
		slog.Error("Couldn't get audio format",
			"Error", err.Error())
		return downloader.PostInfo{}
	}

	mergedFile, mergedCleanup, err := downloadAndMerge(youtubeClient, video, format, audioFormat)
	if err != nil {
		slog.Error("Couldn't download and merge YouTube video",
			"Error", err.Error())
		return downloader.PostInfo{}
	}

	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-YouTube_%s_%s.mp4", video.Author, video.Title))
	return downloader.PostInfo{
		ID: video.ID,
		Medias: []gotgbot.InputMedia{&gotgbot.InputMediaVideo{
			Media:             downloader.InputFileFromReader(filename, mergedFile),
			Width:             int64(video.Formats.Itag(videoStream.ItagNo)[0].Width),
			Height:            int64(video.Formats.Itag(videoStream.ItagNo)[0].Height),
			SupportsStreaming: true,
		}},
		Caption: fmt.Sprintf("<b>%s:</b> %s", video.Author, video.Title),
		Cleanup: mergedCleanup,
	}
}
