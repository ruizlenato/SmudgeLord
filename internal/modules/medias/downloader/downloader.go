// Package downloader provides the shared media download interface and helpers.
package downloader

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/grafov/m3u8"

	"github.com/ruizlenato/smudgelord/internal/database/cache"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

var (
	shutdownCtx = context.Background()
	shutdownMu  sync.RWMutex
)

func SetShutdownContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	shutdownMu.Lock()
	shutdownCtx = ctx
	shutdownMu.Unlock()
}

func ShutdownContext() context.Context {
	shutdownMu.RLock()
	ctx := shutdownCtx
	shutdownMu.RUnlock()
	return ctx
}

func NewRetryCaller(maxAttempts int, startDelay, maxDelay time.Duration) *utils.RetryCaller {
	return &utils.RetryCaller{
		Caller:       utils.DefaultHTTPCaller,
		MaxAttempts:  maxAttempts,
		ExponentBase: 2,
		StartDelay:   startDelay,
		MaxDelay:     maxDelay,
	}
}

func DefaultRetryCaller() *utils.RetryCaller {
	return NewRetryCaller(3, time.Second, 5*time.Second)
}

func LongRetryCaller() *utils.RetryCaller {
	return NewRetryCaller(3, 5*time.Second, 10*time.Second)
}

func fetchURLResponse(media string) ([]byte, *http.Response, error) {
	retryCaller := DefaultRetryCaller()
	response, err := retryCaller.RequestContext(ShutdownContext(), media, utils.RequestParams{
		Method:  "GET",
		Headers: GenericHeaders,
		Cookies: map[string]string{
			"use_hls":               "on",
			"hide_hls_notification": "on",
		},
	})
	if err != nil || response == nil {
		return nil, nil, errors.New("get error")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, nil, fmt.Errorf("unexpected status %d fetching %s", response.StatusCode, media)
	}

	bodyBytes, err := io.ReadAll(response.Body)
	if err != nil {
		response.Body.Close()
		return nil, nil, err
	}

	return bodyBytes, response, nil
}

func FetchURLStreamResponse(media string) (io.ReadCloser, *http.Response, error) {
	retryCaller := DefaultRetryCaller()
	response, err := retryCaller.RequestContext(ShutdownContext(), media, utils.RequestParams{
		Method:  "GET",
		Headers: GenericHeaders,
		Cookies: map[string]string{
			"use_hls":               "on",
			"hide_hls_notification": "on",
		},
	})
	if err != nil || response == nil {
		return nil, nil, errors.New("get error")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, nil, fmt.Errorf("unexpected status %d fetching %s", response.StatusCode, media)
	}

	if err := CheckDiskSpace(response.ContentLength); err != nil {
		response.Body.Close()
		return nil, nil, err
	}

	return response.Body, response, nil
}

func FetchSizeFromURL(mediaURL string) (int64, error) {
	retryCaller := NewRetryCaller(2, 500*time.Millisecond, 2*time.Second)
	response, err := retryCaller.RequestContext(ShutdownContext(), mediaURL, utils.RequestParams{
		Method:  "HEAD",
		Headers: GenericHeaders,
	})
	if err != nil || response == nil {
		return -1, fmt.Errorf("head request error: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return -1, fmt.Errorf("unexpected status %d fetching size of %s", response.StatusCode, mediaURL)
	}

	contentLength := response.Header.Get("Content-Length")
	if contentLength == "" {
		return -1, nil
	}
	size, err := strconv.ParseInt(contentLength, 10, 64)
	if err != nil {
		return -1, nil
	}
	return size, nil
}

func FetchBytesFromURL(media string) ([]byte, error) {
	bodyBytes, response, err := fetchURLResponse(media)
	if err != nil {
		return nil, err
	}
	response.Body.Close()

	if hasM3U8Header(bodyBytes) {
		baseURL, err := m3u8ResponseURL(response, media)
		if err != nil {
			return nil, err
		}
		tmpFile, err := DownloadM3U8(bytes.NewReader(bodyBytes), baseURL, nil, nil)
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmpFile.Name())
		defer tmpFile.Close()

		newBytes, err := io.ReadAll(tmpFile)
		if err != nil {
			return nil, err
		}
		return newBytes, nil
	}

	return bodyBytes, nil
}

func hasM3U8Header(data []byte) bool {
	head := data
	if len(head) > 64 {
		head = head[:64]
	}
	head = bytes.TrimPrefix(head, []byte{0xEF, 0xBB, 0xBF})
	head = bytes.TrimSpace(head)
	return bytes.HasPrefix(head, []byte("#EXTM3U"))
}

func SpoolToTempFile(r io.ReadCloser) (*os.File, func(), error) {
	tmpFile, err := os.CreateTemp("", "smudgelord-media-*")
	if err != nil {
		r.Close()
		return nil, nil, err
	}

	n, err := io.Copy(tmpFile, r)
	r.Close()
	if err != nil {
		tmpFile.Close()
		os.Remove(tmpFile.Name())
		return nil, nil, err
	}

	if n == 0 {
		tmpFile.Close()
		os.Remove(tmpFile.Name())
		return nil, nil, errors.New("empty media response")
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		tmpFile.Close()
		os.Remove(tmpFile.Name())
		return nil, nil, err
	}

	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
	}
	return tmpFile, cleanup, nil
}

func SpoolBytesToTempFile(data []byte) (*os.File, func(), error) {
	return spoolBytesToTempFileWithPattern(data, "smudgelord-media-*")
}

func spoolBytesToTempFileWithPattern(data []byte, pattern string) (*os.File, func(), error) {
	tmpFile, err := os.CreateTemp("", pattern)
	if err != nil {
		return nil, nil, err
	}

	if _, err := tmpFile.Write(data); err != nil {
		tmpFile.Close()
		os.Remove(tmpFile.Name())
		return nil, nil, err
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		tmpFile.Close()
		os.Remove(tmpFile.Name())
		return nil, nil, err
	}

	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
	}
	return tmpFile, cleanup, nil
}

func FetchStreamWithClient(mediaURL string, client *http.Client, anubisSolver AnubisSolver) (*os.File, func(), error) {
	return fetchStreamToTempFile(mediaURL, "smudgelord-media-*", client, anubisSolver)
}

func fetchStreamToTempFile(mediaURL, pattern string, client *http.Client, anubisSolver AnubisSolver) (*os.File, func(), error) {
	if client == nil {
		client = utils.StreamClient
	}

	req, err := http.NewRequestWithContext(ShutdownContext(), "GET", mediaURL, nil)
	if err != nil {
		return nil, nil, err
	}
	for k, v := range GenericHeaders {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}

	prefixBuf := make([]byte, 512)
	prefixLen, readErr := io.ReadFull(resp.Body, prefixBuf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		resp.Body.Close()
		return nil, nil, readErr
	}
	prefix := prefixBuf[:prefixLen]

	if isAnubisChallenge(prefix) {
		resp.Body.Close()
		if anubisSolver != nil {
			solvedBody, solveErr := anubisSolver(mediaURL, client)
			if solveErr != nil {
				return nil, nil, solveErr
			}
			return spoolBytesToTempFileWithPattern(solvedBody, pattern)
		}
		return nil, nil, fmt.Errorf("received Anubis challenge page for %s", mediaURL)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, nil, fmt.Errorf("unexpected status %d fetching %s", resp.StatusCode, mediaURL)
	}

	if err := CheckDiskSpace(resp.ContentLength); err != nil {
		resp.Body.Close()
		return nil, nil, err
	}

	tmpFile, err := os.CreateTemp("", pattern)
	if err != nil {
		resp.Body.Close()
		return nil, nil, err
	}

	var written int64
	if len(prefix) > 0 {
		n, err := tmpFile.Write(prefix)
		if err != nil {
			resp.Body.Close()
			tmpFile.Close()
			os.Remove(tmpFile.Name())
			return nil, nil, err
		}
		written += int64(n)
	}

	if readErr == nil {
		n, err := io.Copy(tmpFile, resp.Body)
		resp.Body.Close()
		if err != nil {
			tmpFile.Close()
			os.Remove(tmpFile.Name())
			return nil, nil, err
		}
		written += n
	} else {
		resp.Body.Close()
	}

	if written == 0 {
		tmpFile.Close()
		os.Remove(tmpFile.Name())
		return nil, nil, errors.New("empty media response")
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		tmpFile.Close()
		os.Remove(tmpFile.Name())
		return nil, nil, err
	}

	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
	}
	return tmpFile, cleanup, nil
}

func FetchStreamFromURL(media string) (io.ReadCloser, func(), error) {
	bodyStream, response, err := FetchURLStreamResponse(media)
	if err != nil {
		return nil, nil, err
	}

	buffered := bufio.NewReader(bodyStream)
	prefix, err := buffered.Peek(64)
	if err != nil && !errors.Is(err, io.EOF) {
		bodyStream.Close()
		return nil, nil, err
	}
	baseURL, err := m3u8ResponseURL(response, media)
	if err != nil {
		bodyStream.Close()
		return nil, nil, err
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	isM3U8 := hasM3U8Header(prefix) || strings.Contains(contentType, "mpegurl") ||
		strings.HasSuffix(strings.ToLower(baseURL.Path), ".m3u8")

	if isM3U8 {
		bodyBytes, err := io.ReadAll(buffered)
		_ = bodyStream.Close()
		if err != nil {
			return nil, nil, err
		}

		tmpFile, err := DownloadM3U8(bytes.NewReader(bodyBytes), baseURL, nil, nil)
		if err != nil {
			return nil, nil, err
		}

		cleanup := func() {
			_ = tmpFile.Close()
			_ = os.Remove(tmpFile.Name())
		}
		return tmpFile, cleanup, nil
	}

	return SpoolToTempFile(struct {
		io.Reader
		io.Closer
	}{buffered, bodyStream})
}

type FetchInfo struct {
	Body        []byte
	StatusCode  int
	ContentType string
}

var extinfNoCommaRegex = regexp.MustCompile(`(?m)^(#EXTINF:-?[0-9.]+)[ \t]*$`)

func decodeM3U8(body []byte) (m3u8.Playlist, m3u8.ListType, error) {
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	return m3u8.DecodeFrom(bytes.NewReader(extinfNoCommaRegex.ReplaceAll(body, []byte("$1,"))), true)
}

func DownloadM3U8(body *bytes.Reader, m3u8URL *url.URL, client *http.Client, anubisSolver AnubisSolver) (*os.File, error) {
	if body == nil {
		return nil, errors.New("missing m3u8 playlist")
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("failed to read m3u8 playlist: %w", err)
	}
	mediaPlaylist, _, mediaURL, err := resolveM3U8Playlist(raw, m3u8URL, client, anubisSolver)
	if err != nil {
		return nil, err
	}

	segmentURLs := make([]string, 0, mediaPlaylist.Count())
	for _, segment := range mediaPlaylist.Segments {
		if segment == nil {
			continue
		}
		segmentURL, err := resolveM3U8Reference(mediaURL, segment.URI)
		if err != nil {
			return nil, fmt.Errorf("invalid m3u8 segment URL: %w", err)
		}
		segmentURLs = append(segmentURLs, segmentURL.String())
	}
	segmentCount := len(segmentURLs)
	if segmentCount == 0 {
		return nil, errors.New("no segments found in media playlist")
	}

	type segmentResult struct {
		index    int
		fileName string
		err      error
	}

	results := make(chan segmentResult, segmentCount)
	segmentFiles := make([]string, segmentCount)
	defer func() {
		for _, fileName := range segmentFiles {
			if fileName != "" {
				os.Remove(fileName)
			}
		}
	}()

	const maxConcurrentSegments = 4
	sem := make(chan struct{}, maxConcurrentSegments)
	var wg sync.WaitGroup

	ctx := ShutdownContext()
	for i, segmentURL := range segmentURLs {
		wg.Add(1)
		go func(index int, segmentURL string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results <- segmentResult{index: index, err: ctx.Err()}
				return
			}

			fileName, err := downloadSegment(segmentURL, client, anubisSolver)
			results <- segmentResult{
				index:    index,
				fileName: fileName,
				err:      err,
			}
		}(i, segmentURL)
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	var failedIndexes []int
	for result := range results {
		if result.err != nil {
			failedIndexes = append(failedIndexes, result.index)
			continue
		}
		segmentFiles[result.index] = result.fileName
	}

	remainingFailures := 0
	var firstErr error
	for _, index := range failedIndexes {
		fileName, err := downloadSegment(segmentURLs[index], client, anubisSolver)
		if err != nil {
			remainingFailures++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		segmentFiles[index] = fileName
	}

	if remainingFailures > 0 {
		return nil, fmt.Errorf("%d/%d segments failed to download (first: %w)", remainingFailures, segmentCount, firstErr)
	}

	return mergeSegments(segmentFiles)
}

type AnubisSolver func(mediaURL string, client *http.Client) ([]byte, error)

func ResolveM3U8Playlist(body []byte, baseURL *url.URL, client *http.Client, anubisSolver AnubisSolver) ([]byte, *url.URL, error) {
	_, mediaBody, mediaURL, err := resolveM3U8Playlist(body, baseURL, client, anubisSolver)
	return mediaBody, mediaURL, err
}

func resolveM3U8Playlist(body []byte, baseURL *url.URL, client *http.Client, anubisSolver AnubisSolver) (*m3u8.MediaPlaylist, []byte, *url.URL, error) {
	const maxMasterDepth = 8
	for depth := 0; ; depth++ {
		playlist, _, err := decodeM3U8(body)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("failed to decode m3u8 playlist: %w", err)
		}

		switch playlist := playlist.(type) {
		case *m3u8.MediaPlaylist:
			return playlist, body, baseURL, nil
		case *m3u8.MasterPlaylist:
			if depth >= maxMasterDepth {
				return nil, nil, nil, fmt.Errorf("m3u8 master playlist nesting exceeds %d", maxMasterDepth)
			}
			var bestVariant *m3u8.Variant
			for _, variant := range playlist.Variants {
				if variant != nil && variant.URI != "" && (bestVariant == nil || variant.Bandwidth > bestVariant.Bandwidth) {
					bestVariant = variant
				}
			}
			if bestVariant == nil {
				return nil, nil, nil, errors.New("no variant found in master playlist")
			}
			variantURL, err := resolveM3U8Reference(baseURL, bestVariant.URI)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("invalid m3u8 variant URL: %w", err)
			}
			body, baseURL, err = fetchM3U8Playlist(variantURL.String(), client, anubisSolver)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("failed to fetch m3u8 variant: %w", err)
			}
		default:
			return nil, nil, nil, fmt.Errorf("unexpected m3u8 playlist type: %T", playlist)
		}
	}
}

func fetchM3U8Playlist(playlistURL string, client *http.Client, anubisSolver AnubisSolver) ([]byte, *url.URL, error) {
	body, resp, err := FetchWithClientAndResponse(playlistURL, client, anubisSolver)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("unexpected status %d fetching %s", resp.StatusCode, playlistURL)
	}
	baseURL, err := m3u8ResponseURL(resp, playlistURL)
	if err != nil {
		return nil, nil, err
	}
	return body, baseURL, nil
}

func m3u8ResponseURL(response *http.Response, fallback string) (*url.URL, error) {
	if response != nil && response.Request != nil && response.Request.URL != nil {
		return response.Request.URL, nil
	}
	return url.Parse(fallback)
}

func resolveM3U8Reference(baseURL *url.URL, uri string) (*url.URL, error) {
	if uri == "" {
		return nil, errors.New("missing playlist URI")
	}
	reference, err := url.Parse(uri)
	if err != nil {
		return nil, err
	}
	if baseURL != nil {
		reference = baseURL.ResolveReference(reference)
	}
	if (reference.Scheme != "http" && reference.Scheme != "https") || reference.Host == "" {
		return nil, fmt.Errorf("expected an absolute HTTP URL for %q", uri)
	}
	return reference, nil
}

func FetchM3U8ToFile(playlistURL string, client *http.Client, anubisSolver AnubisSolver) (*os.File, func(), error) {
	body, baseURL, err := fetchM3U8Playlist(playlistURL, client, anubisSolver)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch m3u8 playlist: %w", err)
	}

	tmpFile, err := DownloadM3U8(bytes.NewReader(body), baseURL, client, anubisSolver)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to download m3u8 playlist: %w", err)
	}

	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
	}
	return tmpFile, cleanup, nil
}

func isAnubisChallenge(body []byte) bool {
	if len(body) > 500 {
		body = body[:500]
	}
	bodyStr := string(body)
	lower := strings.ToLower(bodyStr)
	return strings.Contains(lower, "anubis") ||
		strings.Contains(lower, "making sure you're not a bot") ||
		strings.Contains(lower, "block_page") ||
		strings.Contains(bodyStr, "<title>403")
}

func FetchWithClient(mediaURL string, client *http.Client, anubisSolver AnubisSolver) ([]byte, error) {
	body, _, err := FetchWithClientAndResponse(mediaURL, client, anubisSolver)
	return body, err
}

func FetchWithClientAndResponse(mediaURL string, client *http.Client, anubisSolver AnubisSolver) ([]byte, *http.Response, error) {
	if client == nil {
		client = utils.SegmentClient
	}

	req, err := http.NewRequestWithContext(ShutdownContext(), "GET", mediaURL, nil)
	if err != nil {
		return nil, nil, err
	}
	for k, v := range GenericHeaders {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}

	if isAnubisChallenge(body) {
		if anubisSolver != nil {
			solvedBody, solveErr := anubisSolver(mediaURL, client)
			if solveErr != nil {
				return nil, nil, solveErr
			}
			return solvedBody, &http.Response{
				StatusCode: http.StatusOK,
				Request:    req,
			}, nil
		}
		return nil, nil, fmt.Errorf("received Anubis challenge page for %s", mediaURL)
	}

	return body, resp, nil
}

func BuildAbsoluteURL(base *url.URL, uri string) string {
	if strings.HasPrefix(uri, "http://") || strings.HasPrefix(uri, "https://") {
		return uri
	}
	if strings.HasPrefix(uri, "/") {
		return fmt.Sprintf("%s://%s%s", base.Scheme, base.Host, uri)
	}
	return fmt.Sprintf("%s://%s%s/%s", base.Scheme, base.Host, path.Dir(base.Path), uri)
}

func downloadSegment(segmentURL string, client *http.Client, anubisSolver AnubisSolver) (string, error) {
	return utils.RetryWithBackoff(
		func() (string, error) {
			tmpFile, _, err := fetchStreamToTempFile(segmentURL, "*.ts", client, anubisSolver)
			if err != nil {
				return "", err
			}
			name := tmpFile.Name()
			if err := tmpFile.Close(); err != nil {
				os.Remove(name)
				return "", err
			}
			return name, nil
		},
		3, 500*time.Millisecond, 3*time.Second, 2,
	)
}

func mergeSegments(segmentFiles []string) (*os.File, error) {
	listFile, err := os.CreateTemp("", "*.txt")
	if err != nil {
		return nil, err
	}
	defer os.Remove(listFile.Name())
	defer listFile.Close()

	for _, segmentFile := range segmentFiles {
		if _, err := fmt.Fprintf(listFile, "file '%s'\n", strings.ReplaceAll(segmentFile, "'", `'\''`)); err != nil {
			return nil, err
		}
	}
	if err := listFile.Close(); err != nil {
		return nil, err
	}

	file, err := os.CreateTemp("", "SmudgeLord*.mp4")
	if err != nil {
		return nil, err
	}
	outputPath := file.Name()
	if err := file.Close(); err != nil {
		os.Remove(outputPath)
		return nil, err
	}

	res, err := utils.RunFFmpeg(ShutdownContext(), utils.DefaultFFmpegTimeout, nil,
		"-y",
		"-f", "concat",
		"-safe", "0",
		"-i", listFile.Name(),
		"-c", "copy",
		outputPath)
	if err != nil {
		os.Remove(outputPath)
		if res.Stderr != "" {
			return nil, fmt.Errorf("%w: %s", err, res.Stderr)
		}
		return nil, err
	}

	file, err = os.OpenFile(outputPath, os.O_RDWR, 0)
	if err != nil {
		os.Remove(outputPath)
		return nil, err
	}
	return file, nil
}

type MediaResult struct {
	Index   int
	Media   gotgbot.InputMedia
	Cleanup func()
	Err     error
}

const (
	maxConcurrentMediaPerPost = 4
	maxConcurrentMediaGlobal  = 12
)

var globalMediaDownloadSem = make(chan struct{}, maxConcurrentMediaGlobal)

func DownloadAllMedia[T any](items []T, download func(index int, item T) (gotgbot.InputMedia, func(), error)) []MediaResult {
	return DownloadAllMediaContext(ShutdownContext(), items, download)
}

func DownloadAllMediaContext[T any](ctx context.Context, items []T, download func(index int, item T) (gotgbot.InputMedia, func(), error)) []MediaResult {
	return downloadAllMediaWithLimits(ctx, items, maxConcurrentMediaPerPost, globalMediaDownloadSem, download)
}

func downloadAllMediaWithLimits[T any](ctx context.Context, items []T, perPostLimit int, globalSem chan struct{}, download func(index int, item T) (gotgbot.InputMedia, func(), error)) []MediaResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(items) == 0 {
		return make([]MediaResult, 0)
	}
	if perPostLimit <= 0 {
		perPostLimit = 1
	}

	perPostSem := make(chan struct{}, min(perPostLimit, len(items)))
	ordered := make([]MediaResult, len(items))
	var wg sync.WaitGroup

	for i, item := range items {
		select {
		case perPostSem <- struct{}{}:
		case <-ctx.Done():
			for j := i; j < len(items); j++ {
				ordered[j] = MediaResult{Index: j, Err: ctx.Err()}
			}
			wg.Wait()
			return ordered
		}
		wg.Add(1)
		go func(index int, it T) {
			defer wg.Done()
			defer func() { <-perPostSem }()
			if globalSem != nil {
				select {
				case globalSem <- struct{}{}:
					defer func() { <-globalSem }()
				case <-ctx.Done():
					ordered[index] = MediaResult{Index: index, Err: ctx.Err()}
					return
				}
			}
			media, cleanup, err := download(index, it)
			ordered[index] = MediaResult{Index: index, Media: media, Cleanup: cleanup, Err: err}
		}(i, item)
	}

	wg.Wait()
	return ordered
}

func TruncateUTF8Caption(caption, url, text string, mediaCount int) string {
	const maxSizeCaption = 1024
	const maxQuotedTextRunes = 248
	var textLink string

	if mediaCount > 1 {
		textLink = fmt.Sprintf("\n\n<a href='%s'>🔗 %s</a>", url, text)
	}

	if len(caption)+len(textLink) <= maxSizeCaption {
		return caption + textLink
	}

	caption = limitQuotedBlockText(caption, maxQuotedTextRunes)
	if len(caption)+len(textLink) <= maxSizeCaption {
		return caption + textLink
	}

	if pre, blockquote, ok := splitCaptionByBlockquote(caption); ok {
		allowedPreBytes := maxSizeCaption - len(textLink) - len(blockquote) - len("...")
		if allowedPreBytes < 0 {
			allowedPreBytes = 0
		}

		truncatedPre := truncateUTF8ByBytes(pre, allowedPreBytes)
		candidate := utils.SanitizeTelegramHTML(truncatedPre + "..." + blockquote)
		if len(candidate)+len(textLink) <= maxSizeCaption {
			if textLink != "" {
				candidate += textLink
			}
			return candidate
		}
	}

	allowedContentBytes := maxSizeCaption - len(textLink) - len("...")
	if allowedContentBytes < 0 {
		allowedContentBytes = 0
	}

	result := utils.SanitizeTelegramHTML(truncateUTF8ByBytes(caption, allowedContentBytes) + "...")
	if textLink != "" {
		result += textLink
	}
	return result
}

func truncateUTF8ByBytes(text string, allowedBytes int) string {
	if allowedBytes <= 0 || text == "" {
		return ""
	}

	truncated := make([]rune, 0, len(text))
	currentLength := 0
	for _, r := range text {
		currentLength += utf8.RuneLen(r)
		if currentLength > allowedBytes {
			break
		}
		truncated = append(truncated, r)
	}

	return string(truncated)
}

func splitCaptionByBlockquote(caption string) (string, string, bool) {
	start := strings.Index(caption, "<blockquote>")
	end := strings.Index(caption, "</blockquote>")
	if start < 0 || end < 0 || end < start {
		return "", "", false
	}
	end += len("</blockquote>")
	return caption[:start], caption[start:end], true
}

func limitQuotedBlockText(caption string, maxRunes int) string {
	start := strings.Index(caption, "<blockquote>")
	end := strings.Index(caption, "</blockquote>")
	if start < 0 || end < 0 || end < start {
		return caption
	}

	endTagStart := end
	end += len("</blockquote>")
	block := caption[start:end]

	lineBreak := strings.Index(block, "\n")
	if lineBreak < 0 || lineBreak >= endTagStart-start {
		return caption
	}

	prefix := block[:lineBreak+1]
	quoteText := block[lineBreak+1 : endTagStart-start]
	suffix := block[endTagStart-start:]

	if utf8.RuneCountInString(quoteText) <= maxRunes {
		return caption
	}

	trimmed := []rune(quoteText)
	quoteText = string(trimmed[:maxRunes]) + "\n..."

	limitedBlock := prefix + quoteText + suffix
	return caption[:start] + limitedBlock + caption[end:]
}

// MergeAudioVideoFiles merges video and audio temp files using ffmpeg and returns
// the merged file. The caller must call the returned cleanup function when done.
func MergeAudioVideoFiles(videoPath, audioPath string) (*os.File, func(), error) {
	tempOutput, err := os.CreateTemp("", "merge-output-*.mp4")
	if err != nil {
		return nil, nil, err
	}
	tempOutputName := tempOutput.Name()
	_ = tempOutput.Close()

	res, err := utils.RunFFmpeg(ShutdownContext(), 2*time.Minute, nil,
		"-i", videoPath,
		"-i", audioPath,
		"-c", "copy",
		"-shortest",
		"-y", tempOutputName,
	)

	if err != nil {
		os.Remove(tempOutputName)
		if res.Stderr != "" {
			return nil, nil, fmt.Errorf("%w: %s", err, res.Stderr)
		}
		return nil, nil, err
	}

	outFile, err := os.Open(tempOutputName)
	if err != nil {
		os.Remove(tempOutputName)
		return nil, nil, err
	}

	cleanup := func() {
		_ = outFile.Close()
		_ = os.Remove(tempOutputName)
	}
	return outFile, cleanup, nil
}

var ErrNoCacheableMedia = errors.New("no cacheable media in sent messages")

func SetMediaCache(messages []gotgbot.Message, postInfo PostInfo) error {
	if postInfo.Incomplete || len(messages) == 0 {
		return ErrNoCacheableMedia
	}

	var (
		medias        []string
		article       string
		articleMedias []string
		invertMedia   bool
	)

	for _, message := range messages {
		if message.RichMessage != nil {
			medias = append(medias, richMessageFileIDs(message.RichMessage.Blocks, len(postInfo.Medias))...)
			if postInfo.Article != nil {
				articleMedias = richMessageFileIDs(message.RichMessage.Blocks, len(postInfo.Article.Media))
				if len(articleMedias) != len(postInfo.Article.Media) {
					return ErrNoCacheableMedia
				}
				article = postInfo.Article.HTML
			}
			invertMedia = invertMedia || postInfo.InvertMedia
			continue
		}
		invertMedia = invertMedia || message.ShowCaptionAboveMedia

		if len(message.Photo) > 0 {
			medias = append(medias, "p:"+message.Photo[0].FileId)
			continue
		}
		if message.Video != nil {
			medias = append(medias, "v:"+message.Video.FileId)
		}
	}

	if article == "" && postInfo.Article != nil &&
		len(postInfo.Article.Media) == len(postInfo.Medias) &&
		len(medias) == len(postInfo.Medias) {
		article = postInfo.Article.HTML
		articleMedias = medias
	}

	if len(medias) != len(postInfo.Medias) || (len(medias) == 0 && len(articleMedias) == 0) {
		return ErrNoCacheableMedia
	}

	album := Medias{
		Caption:       sanitizeCaptionForCache(postInfo.Caption),
		Medias:        medias,
		InvertMedia:   invertMedia,
		Article:       article,
		ArticleMedias: articleMedias,
	}

	jsonValue, err := json.Marshal(album)
	if err != nil {
		return fmt.Errorf("couldn't marshal JSON: %v", err)
	}

	if err := cache.SetCache("media-cache:"+postInfo.ID, jsonValue, 48*time.Hour); err != nil {
		if !strings.Contains(err.Error(), "connect: connection refused") {
			return err
		}
		return nil
	}

	return nil
}

func AppendCaptionParagraph(sb *strings.Builder, caption string) {
	if caption == "" {
		return
	}
	sb.WriteString("<p>")
	sb.WriteString(strings.ReplaceAll(caption, "\n", "<br/>"))
	sb.WriteString("</p>\n")
}

var trailingOpenLinkRegex = regexp.MustCompile(`(?s)\s*<a\s+href=['"][^'"]+['"]>\s*🔗\s*[^<]*</a>\s*$`)

func sanitizeCaptionForCache(caption string) string {
	if caption == "" {
		return caption
	}

	return strings.TrimSpace(trailingOpenLinkRegex.ReplaceAllString(caption, ""))
}

func richMessageFileIDs(blocks gotgbot.RichBlockArray, max int) []string {
	ids := make([]string, 0, max)
	var walk func(blocks []gotgbot.RichBlock)
	walk = func(blocks []gotgbot.RichBlock) {
		if len(ids) >= max {
			return
		}
		for _, block := range blocks {
			if len(ids) >= max {
				return
			}
			switch b := block.(type) {
			case gotgbot.RichBlockPhoto:
				if len(b.Photo) > 0 {
					ids = append(ids, "p:"+b.Photo[0].FileId)
				}
			case gotgbot.RichBlockVideo:
				ids = append(ids, "v:"+b.Video.FileId)
			case gotgbot.RichBlockSlideshow:
				walk(b.Blocks)
			case gotgbot.RichBlockCollage:
				walk(b.Blocks)
			case gotgbot.RichBlockBlockQuotation:
				walk(b.Blocks)
			case gotgbot.RichBlockDetails:
				walk(b.Blocks)
			}
		}
	}
	walk(blocks)
	return ids
}

func GetMediaCache(postID string) (PostInfo, error) {
	cached, err := cache.GetCache("media-cache:" + postID)
	if err != nil {
		return PostInfo{}, err
	}

	var medias Medias
	if err := json.Unmarshal([]byte(cached), &medias); err != nil {
		return PostInfo{}, fmt.Errorf("couldn't unmarshal medias JSON: %v", err)
	}

	inputMedias := make([]gotgbot.InputMedia, 0, len(medias.Medias))
	for _, raw := range medias.Medias {
		mediaID := raw
		mediaType := ""

		if strings.HasPrefix(raw, "p:") {
			mediaType = "photo"
			mediaID = strings.TrimPrefix(raw, "p:")
		} else if strings.HasPrefix(raw, "v:") {
			mediaType = "video"
			mediaID = strings.TrimPrefix(raw, "v:")
		}

		if mediaType == "" {
			switch utils.FileTypeByFileID(mediaID) {
			case 2:
				mediaType = "photo"
			case 4, 9:
				mediaType = "video"
			default:
				continue
			}
		}

		switch mediaType {
		case "photo":
			inputMedias = append(inputMedias, &gotgbot.InputMediaPhoto{
				Media:                 gotgbot.InputFileByID(mediaID),
				ShowCaptionAboveMedia: medias.InvertMedia,
			})
		case "video":
			inputMedias = append(inputMedias, &gotgbot.InputMediaVideo{
				Media:                 gotgbot.InputFileByID(mediaID),
				ShowCaptionAboveMedia: medias.InvertMedia,
				SupportsStreaming:     true,
			})
		}
	}

	var articleContent *ArticleContent
	if medias.Article != "" && len(medias.ArticleMedias) > 0 {
		articleMedia := make([]gotgbot.InputRichMessageMedia, 0, len(medias.ArticleMedias))
		for i, raw := range medias.ArticleMedias {
			mediaID := raw
			mediaType := ""

			if strings.HasPrefix(raw, "p:") {
				mediaType = "photo"
				mediaID = strings.TrimPrefix(raw, "p:")
			} else if strings.HasPrefix(raw, "v:") {
				mediaType = "video"
				mediaID = strings.TrimPrefix(raw, "v:")
			}

			if mediaType == "" {
				switch utils.FileTypeByFileID(mediaID) {
				case 2:
					mediaType = "photo"
				case 4, 9:
					mediaType = "video"
				default:
					continue
				}
			}

			id := strconv.Itoa(i + 1)
			switch mediaType {
			case "photo":
				articleMedia = append(articleMedia, gotgbot.InputRichMessageMedia{
					Id:    id,
					Media: &gotgbot.InputMediaPhoto{Media: gotgbot.InputFileByID(mediaID)},
				})
			case "video":
				articleMedia = append(articleMedia, gotgbot.InputRichMessageMedia{
					Id:    id,
					Media: &gotgbot.InputMediaVideo{Media: gotgbot.InputFileByID(mediaID)},
				})
			}
		}
		if len(articleMedia) > 0 {
			articleContent = &ArticleContent{HTML: medias.Article, Media: articleMedia}
		}
	}

	return PostInfo{
		ID:          postID,
		Medias:      inputMedias,
		Caption:     medias.Caption,
		InvertMedia: medias.InvertMedia,
		Article:     articleContent,
	}, nil
}

func SetYoutubeCache(replied *gotgbot.Message, youtubeID string) error {
	var youtube YouTube

	cached, _ := cache.GetCache("youtube-cache:" + youtubeID)
	if cached != "" {
		if err := json.Unmarshal([]byte(cached), &youtube); err != nil {
			return fmt.Errorf("couldn't unmarshal youtube JSON: %w", err)
		}
	}

	if replied == nil {
		return errors.New("youtube message is nil")
	}

	if replied.Video != nil {
		youtube = YouTube{Caption: replied.Caption, Video: replied.Video.FileId, Audio: youtube.Audio}
	} else if replied.Audio != nil {
		youtube = YouTube{Caption: replied.Caption, Video: youtube.Video, Audio: replied.Audio.FileId}
	}

	jsonValue, err := json.Marshal(youtube)
	if err != nil {
		return fmt.Errorf("couldn't marshal youtube JSON: %w", err)
	}

	if err := cache.SetCache("youtube-cache:"+youtubeID, jsonValue, 168*time.Hour); err != nil {
		if !strings.Contains(err.Error(), "connect: connection refused") {
			return err
		}
		return nil
	}

	return nil
}

func GetYoutubeCache(youtubeID string, format string) (string, string, error) {
	cached, err := cache.GetCache("youtube-cache:" + youtubeID)
	if err != nil {
		return "", "", err
	}

	var youtube YouTube
	if err := json.Unmarshal([]byte(cached), &youtube); err != nil {
		return "", "", fmt.Errorf("couldn't unmarshal youtube JSON: %v", err)
	}

	if err := cache.SetCache("youtube-cache:"+youtubeID, cached, 168*time.Hour); err != nil {
		return "", "", fmt.Errorf("couldn't reset cache expiration: %v", err)
	}

	switch format {
	case "video":
		if youtube.Video == "" {
			return "", "", errors.New("video not found")
		}
		return youtube.Video, youtube.Caption, nil
	case "audio":
		if youtube.Audio == "" {
			return "", "", errors.New("audio not found")
		}
		return youtube.Audio, youtube.Caption, nil
	default:
		return "", "", nil
	}
}
