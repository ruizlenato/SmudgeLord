package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ruizlenato/youtubedl"

	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
)

const (
	invidiousAPITimeout        = 20 * time.Second
	invidiousInstanceCooldown  = 5 * time.Minute
	invidiousPermanentCooldown = 1 * time.Hour
	invidiousMaxCooldown       = 24 * time.Hour
	invidiousListTTL           = 30 * time.Minute
	invidiousListURL           = "https://api.invidious.io/instances.json"
	invidiousChunkSize         = 2 << 20
	invidiousMaxWorkers        = 8
	invidiousChunkRetries      = 3
	invidiousChunkRetryDelay   = 500 * time.Millisecond
	invidiousFetchAttempts     = 2
	invidiousRetryDelay        = 2 * time.Second
)

var errInvidiousRangeUnsupported = errors.New("stream from Invidious does not support range requests")

type invidiousStatusError struct {
	status int
}

func (e invidiousStatusError) Error() string {
	return fmt.Sprintf("unexpected status %d", e.status)
}

var invidiousSeedInstances = []string{
	"https://yt.chocolatemoo53.com",
	"https://inv.nadeko.net",
	"https://invidious.nerdvpn.de",
	"https://invidious.tiekoetter.com",
}

var (
	invidiousMu           sync.Mutex
	invidiousInstances    []string
	invidiousInstancesExp time.Time
	instanceCooldowns     downloader.CooldownTracker
	invidiousStrikes      = make(map[string]int)
	invidiousRouteCounter uint64
	invidiousLastGood     string

	invidiousHTTPClient = &http.Client{
		Timeout: invidiousAPITimeout,
		Transport: &http.Transport{
			ResponseHeaderTimeout: invidiousAPITimeout,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
		},
	}

	invidiousStreamClient = &http.Client{
		Transport: &http.Transport{
			ResponseHeaderTimeout: 30 * time.Second,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
		},
	}
)

type invidiousPayload struct {
	Title           string           `json:"title"`
	Author          string           `json:"author"`
	VideoID         string           `json:"videoId"`
	LengthSeconds   any              `json:"lengthSeconds"`
	AdaptiveFormats []map[string]any `json:"adaptiveFormats"`
	FormatStreams   []map[string]any `json:"formatStreams"`
	VideoThumbnails []map[string]any `json:"videoThumbnails"`
	Error           string           `json:"error"`
}

func fetchInvidiousVideoByURL(videoURL string) (*youtubedl.Video, error) {
	videoID, err := youtubedl.ExtractVideoID(videoURL)
	if err != nil {
		return nil, err
	}

	video, _, err := fetchInvidiousVideo(videoID)
	if err != nil {
		return nil, err
	}

	slog.Info("YouTube video resolved through Invidious", "URL", videoURL)
	return video, nil
}

func fetchInvidiousVideo(videoID string) (*youtubedl.Video, string, error) {
	ctx := lifecycle.ShutdownContext()
	var lastErr error

	for attempt := 1; attempt <= invidiousFetchAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return nil, "", ctx.Err()
			case <-time.After(invidiousRetryDelay):
			}
		}

		instances := orderedInvidiousInstances()
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		for _, instance := range instances {
			video, err := fetchInvidiousVideoFromInstance(ctx, instance, videoID)
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, "", ctxErr
			}
			if err != nil {
				markInvidiousInstanceFailed(instance, err)
				lastErr = err
				slog.Info("Invidious instance failed", "Instance", instance, "VideoID", videoID, "Attempt", attempt, "Error", err.Error())
				continue
			}

			markInvidiousInstanceSucceeded(instance)
			setInvidiousLastGood(instance)
			return video, instance, nil
		}
	}

	if lastErr == nil {
		lastErr = errors.New("no Invidious instance available")
	}
	return nil, "", lastErr
}

func fetchInvidiousVideoFromInstance(ctx context.Context, instance, videoID string) (*youtubedl.Video, error) {
	response, err := invidiousGet(ctx, fmt.Sprintf("%s/api/v1/videos/%s", instance, videoID))
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	var payload invidiousPayload
	if err := json.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(&payload); err != nil {
		return nil, err
	}

	if payload.Error != "" {
		return nil, errors.New(payload.Error)
	}

	return buildInvidiousVideo(videoID, payload)
}

func invidiousGet(ctx context.Context, targetURL string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	for key, value := range downloader.GenericHeaders {
		request.Header.Set(key, value)
	}

	response, err := invidiousHTTPClient.Do(request)
	if err != nil {
		return nil, err
	}

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, invidiousStatusError{status: response.StatusCode}
	}

	return response, nil
}

func invidiousPermanentFailure(err error) bool {
	var statusErr invidiousStatusError
	if errors.As(err, &statusErr) {
		return statusErr.status == http.StatusUnauthorized || statusErr.status == http.StatusForbidden
	}

	message := strings.ToLower(err.Error())
	return strings.Contains(message, "credentials_required") || strings.Contains(message, "disabled by the administrator")
}

func buildInvidiousVideo(videoID string, payload invidiousPayload) (*youtubedl.Video, error) {
	video := &youtubedl.Video{
		ID:       videoID,
		Title:    payload.Title,
		Author:   payload.Author,
		Duration: time.Duration(invidiousInt(payload.LengthSeconds)) * time.Second,
	}

	rawFormats := make([]map[string]any, 0, len(payload.FormatStreams)+len(payload.AdaptiveFormats))
	rawFormats = append(rawFormats, payload.FormatStreams...)
	rawFormats = append(rawFormats, payload.AdaptiveFormats...)

	formats := make([]youtubedl.Format, 0, len(rawFormats))
	audioSlots := make(map[int]int)
	audioOriginal := make(map[int]bool)
	videoItags := make(map[int]bool)

	for _, raw := range rawFormats {
		format, ok := invidiousFormat(raw)
		if !ok {
			continue
		}

		if format.AudioChannels > 0 {
			original := strings.Contains(format.URL, "acont%3Doriginal") || strings.Contains(format.URL, "acont=original")
			if index, exists := audioSlots[format.ItagNo]; exists {
				if original && !audioOriginal[format.ItagNo] {
					formats[index] = format
					audioOriginal[format.ItagNo] = true
				}
				continue
			}
			audioSlots[format.ItagNo] = len(formats)
			audioOriginal[format.ItagNo] = original
		} else {
			if videoItags[format.ItagNo] {
				continue
			}
			videoItags[format.ItagNo] = true
		}

		formats = append(formats, format)
	}

	if !hasInvidiousPlayableFormats(formats) {
		return nil, errors.New("no playable formats in Invidious response")
	}

	video.Thumbnails = invidiousThumbnails(videoID, payload.VideoThumbnails)
	video.Formats = formats
	return video, nil
}

func invidiousThumbnails(videoID string, raw []map[string]any) []youtubedl.Thumbnail {
	thumbnails := make([]youtubedl.Thumbnail, 0, len(raw)+1)

	for _, item := range raw {
		thumbnailURL := invidiousString(item["url"])
		if thumbnailURL == "" {
			continue
		}

		thumbnails = append(thumbnails, youtubedl.Thumbnail{
			URL:    thumbnailURL,
			Width:  uint(invidiousInt(item["width"])),
			Height: uint(invidiousInt(item["height"])),
		})
	}

	if len(thumbnails) == 0 {
		thumbnails = append(thumbnails, youtubedl.Thumbnail{
			URL:    fmt.Sprintf("https://i.ytimg.com/vi/%s/hqdefault.jpg", videoID),
			Width:  480,
			Height: 360,
		})
	}

	sort.SliceStable(thumbnails, func(i, j int) bool {
		return thumbnails[i].Width*thumbnails[i].Height < thumbnails[j].Width*thumbnails[j].Height
	})

	return thumbnails
}

func invidiousFormat(raw map[string]any) (youtubedl.Format, bool) {
	itag := invidiousInt(raw["itag"])
	streamURL := invidiousString(raw["url"])
	if itag == 0 || streamURL == "" {
		return youtubedl.Format{}, false
	}

	width, height := invidiousSize(invidiousString(raw["size"]))

	return youtubedl.Format{
		ItagNo:          itag,
		URL:             streamURL,
		MimeType:        invidiousString(raw["type"]),
		Bitrate:         invidiousInt(raw["bitrate"]),
		ContentLength:   int64(invidiousInt(raw["clen"])),
		QualityLabel:    invidiousString(raw["qualityLabel"]),
		AudioQuality:    invidiousString(raw["audioQuality"]),
		AudioChannels:   invidiousInt(raw["audioChannels"]),
		AudioSampleRate: strconv.Itoa(invidiousInt(raw["audioSampleRate"])),
		FPS:             invidiousInt(raw["fps"]),
		Width:           width,
		Height:          height,
	}, true
}

func hasInvidiousPlayableFormats(formats []youtubedl.Format) bool {
	hasVideo := false
	hasAudio := false

	for _, format := range formats {
		if format.URL == "" {
			continue
		}
		if strings.Contains(format.MimeType, "video/mp4") && format.QualityLabel != "" {
			hasVideo = true
		}
		if format.AudioChannels > 0 {
			hasAudio = true
		}
	}

	return hasVideo && hasAudio
}

func invidiousInt(value any) int {
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case json.Number:
		number, err := typed.Int64()
		if err != nil {
			return 0
		}
		return int(number)
	case string:
		number, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0
		}
		return number
	}
	return 0
}

func invidiousString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	}
	return ""
}

func invidiousSize(size string) (int, int) {
	parts := strings.SplitN(size, "x", 2)
	if len(parts) != 2 {
		return 0, 0
	}

	width, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0
	}
	height, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0
	}

	return width, height
}

func invidiousInstanceList() []string {
	invidiousMu.Lock()
	cached := invidiousInstances
	valid := len(cached) > 0 && time.Now().Before(invidiousInstancesExp)
	invidiousMu.Unlock()

	if valid {
		return cached
	}

	fetched := fetchInvidiousInstanceList()

	invidiousMu.Lock()
	defer invidiousMu.Unlock()

	merged := make([]string, 0, len(fetched)+len(invidiousSeedInstances))
	seen := make(map[string]bool, len(fetched)+len(invidiousSeedInstances))
	for _, instance := range append(fetched, invidiousSeedInstances...) {
		if instance == "" || seen[instance] {
			continue
		}
		seen[instance] = true
		merged = append(merged, instance)
	}

	if len(merged) > 0 {
		invidiousInstances = merged
		invidiousInstancesExp = time.Now().Add(invidiousListTTL)
	}

	return invidiousInstances
}

func fetchInvidiousInstanceList() []string {
	response, err := invidiousGet(lifecycle.ShutdownContext(), invidiousListURL)
	if err != nil {
		return nil
	}
	defer response.Body.Close()

	var entries [][]any
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&entries); err != nil {
		return nil
	}

	instances := make([]string, 0, len(entries))
	for _, entry := range entries {
		if len(entry) < 2 {
			continue
		}
		host, _ := entry[0].(string)
		meta, _ := entry[1].(map[string]any)
		api, _ := meta["api"].(bool)
		if host == "" || !api {
			continue
		}
		instances = append(instances, "https://"+host)
	}

	return instances
}

func orderedInvidiousInstances() []string {
	list := invidiousInstanceList()
	if len(list) == 0 {
		return nil
	}

	lastGood := getInvidiousLastGood()
	start := int(atomic.AddUint64(&invidiousRouteCounter, 1)-1) % len(list)
	ordered := make([]string, 0, len(list))
	cooledDown := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))

	if lastGood != "" && slices.Contains(list, lastGood) && !instanceCooldowns.Active(lastGood) {
		ordered = append(ordered, lastGood)
		seen[lastGood] = true
	}

	for i := 0; i < len(list); i++ {
		instance := list[(start+i)%len(list)]
		if seen[instance] {
			continue
		}
		seen[instance] = true

		if instanceCooldowns.Active(instance) {
			cooledDown = append(cooledDown, instance)
			continue
		}
		ordered = append(ordered, instance)
	}

	return append(ordered, cooledDown...)
}

func getInvidiousLastGood() string {
	invidiousMu.Lock()
	defer invidiousMu.Unlock()
	return invidiousLastGood
}

func setInvidiousLastGood(instance string) {
	invidiousMu.Lock()
	invidiousLastGood = instance
	invidiousMu.Unlock()
}

func markInvidiousInstanceFailed(instance string, err error) {
	invidiousMu.Lock()
	defer invidiousMu.Unlock()

	if !invidiousPermanentFailure(err) {
		instanceCooldowns.Set(instance, invidiousInstanceCooldown)
		return
	}

	invidiousStrikes[instance]++
	cooldown := invidiousPermanentCooldown
	for strike := 1; strike < invidiousStrikes[instance] && cooldown < invidiousMaxCooldown; strike++ {
		cooldown *= 2
	}
	if cooldown > invidiousMaxCooldown {
		cooldown = invidiousMaxCooldown
	}

	instanceCooldowns.Set(instance, cooldown)
}

func markInvidiousInstanceSucceeded(instance string) {
	invidiousMu.Lock()
	delete(invidiousStrikes, instance)
	instanceCooldowns.Set(instance, 0)
	invidiousMu.Unlock()
}

func downloadInvidiousFormat(video *youtubedl.Video, format *youtubedl.Format) (*os.File, func(), error) {
	if format == nil || format.URL == "" {
		return nil, nil, errors.New("YouTube — Invidious format has no stream URL")
	}

	file, cleanup, err := tryInvidiousStreamURLs([]string{format.URL}, format.ContentLength)
	if err == nil {
		return file, cleanup, nil
	}
	if isTerminalInvidiousStreamError(err) {
		return nil, nil, err
	}

	if fallbackURLs := invidiousFallbackStreamURLs(video, format); len(fallbackURLs) > 0 {
		fallbackFile, fallbackCleanup, fallbackErr := tryInvidiousStreamURLs(fallbackURLs, format.ContentLength)
		if fallbackErr == nil {
			return fallbackFile, fallbackCleanup, nil
		}
		if isTerminalInvidiousStreamError(fallbackErr) {
			return nil, nil, fallbackErr
		}
		err = fallbackErr
	}

	return nil, nil, fmt.Errorf("YouTube — Failed to download Invidious stream: %w", err)
}

func tryInvidiousStreamURLs(streamURLs []string, contentLength int64) (*os.File, func(), error) {
	var lastErr error
	for _, streamURL := range streamURLs {
		file, cleanup, err := downloadInvidiousRanged(streamURL, contentLength)
		if err == nil {
			return file, cleanup, nil
		}
		if isTerminalInvidiousStreamError(err) {
			return nil, nil, err
		}

		file, cleanup, err = downloader.FetchStreamWithClient(streamURL, invidiousStreamClient, nil)
		if err == nil {
			return file, cleanup, nil
		}
		if isTerminalInvidiousStreamError(err) {
			return nil, nil, err
		}
		lastErr = err
	}

	if lastErr == nil {
		lastErr = errors.New("no stream URL available")
	}
	return nil, nil, lastErr
}

func downloadInvidiousRanged(streamURL string, contentLength int64) (*os.File, func(), error) {
	ctx, cancel := context.WithCancel(lifecycle.ShutdownContext())
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if contentLength <= 0 {
		return nil, nil, errInvidiousRangeUnsupported
	}
	if contentLength > downloader.MaxBigVideoSize {
		return nil, nil, downloader.NewFileTooLargeError(contentLength, downloader.MaxBigVideoSize)
	}

	if err := downloader.CheckDiskSpace(contentLength); err != nil {
		return nil, nil, err
	}

	tmpFile, err := os.CreateTemp("", "smudgelord-media-*")
	if err != nil {
		return nil, nil, err
	}

	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
	}

	chunkCount := (contentLength + invidiousChunkSize - 1) / invidiousChunkSize
	var (
		next     atomic.Int64
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)

	fail := func(failure error) {
		errMu.Lock()
		if firstErr == nil {
			firstErr = failure
			cancel()
		}
		errMu.Unlock()
	}

	for worker := 0; worker < invidiousMaxWorkers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var chunk bytes.Buffer
			for {
				index := next.Add(1) - 1
				if index >= chunkCount || ctx.Err() != nil {
					return
				}

				from := index * invidiousChunkSize
				to := from + invidiousChunkSize - 1
				if to > contentLength-1 {
					to = contentLength - 1
				}

				data, err := fetchInvidiousRange(ctx, streamURL, from, to, &chunk)
				if err != nil {
					fail(err)
					return
				}

				if int64(len(data)) != to-from+1 {
					fail(fmt.Errorf("chunk %d-%d has invalid size: expected=%d actual=%d", from, to, to-from+1, len(data)))
					return
				}

				if _, err := tmpFile.WriteAt(data, from); err != nil {
					fail(err)
					return
				}
			}
		}()
	}

	wg.Wait()

	if firstErr != nil {
		cleanup()
		return nil, nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return nil, nil, err
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, nil, err
	}

	return tmpFile, cleanup, nil
}

func fetchInvidiousRange(ctx context.Context, streamURL string, from, to int64, chunk *bytes.Buffer) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < invidiousChunkRetries; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		data, err := fetchInvidiousRangeOnce(ctx, streamURL, from, to, chunk)
		if err == nil {
			return data, nil
		}

		lastErr = err
		if errors.Is(err, errInvidiousRangeUnsupported) {
			return nil, err
		}

		if attempt < invidiousChunkRetries-1 {
			timer := time.NewTimer(invidiousChunkRetryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
	}

	return nil, lastErr
}

func fetchInvidiousRangeOnce(ctx context.Context, streamURL string, from, to int64, chunk *bytes.Buffer) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		return nil, err
	}
	for key, value := range downloader.GenericHeaders {
		request.Header.Set(key, value)
	}
	request.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to))

	response, err := invidiousStreamClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	if response.StatusCode == http.StatusOK {
		return nil, errInvidiousRangeUnsupported
	}
	if response.StatusCode != http.StatusPartialContent {
		return nil, fmt.Errorf("unexpected status %d", response.StatusCode)
	}

	expected := to - from + 1
	if response.ContentLength > expected {
		return nil, fmt.Errorf("chunk %d-%d has invalid Content-Length: %d", from, to, response.ContentLength)
	}
	chunk.Reset()
	chunk.Grow(int(expected) + bytes.MinRead)
	_, err = chunk.ReadFrom(io.LimitReader(response.Body, expected+1))
	return chunk.Bytes(), err
}

func isTerminalInvidiousStreamError(err error) bool {
	var diskErr *downloader.DiskSpaceError
	var sizeErr *downloader.FileTooLargeError
	return errors.As(err, &diskErr) || errors.As(err, &sizeErr) || errors.Is(err, context.Canceled)
}

func invidiousFallbackStreamURLs(video *youtubedl.Video, format *youtubedl.Format) []string {
	if video == nil || video.ID == "" {
		return nil
	}

	refreshed, instance, err := fetchInvidiousVideo(video.ID)
	if err != nil {
		return nil
	}

	fallbackURLs := make([]string, 0, 2)
	for _, refreshedFormat := range refreshed.Formats {
		if refreshedFormat.ItagNo == format.ItagNo && refreshedFormat.URL != "" && refreshedFormat.URL != format.URL {
			fallbackURLs = append(fallbackURLs, refreshedFormat.URL)
			break
		}
	}

	return append(fallbackURLs, fmt.Sprintf("%s/latest_version?id=%s&itag=%d&local=true", instance, video.ID, format.ItagNo))
}
