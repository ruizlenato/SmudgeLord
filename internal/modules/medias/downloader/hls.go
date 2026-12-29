package downloader

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/grafov/m3u8"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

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

	ctx := lifecycle.ShutdownContext()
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

func downloadSegment(segmentURL string, client *http.Client, anubisSolver AnubisSolver) (string, error) {
	return httpclient.RetryWithBackoff(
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

	res, err := utils.RunFFmpeg(lifecycle.ShutdownContext(), utils.DefaultFFmpegTimeout, nil,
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
