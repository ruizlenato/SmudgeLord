package downloader

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/grafov/m3u8"

	"github.com/ruizlenato/smudgelord/internal/ffmpeg"
	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
)

var extinfNoCommaRegex = regexp.MustCompile(`(?m)^(#EXTINF:-?[0-9.]+)[ \t]*$`)

const maxM3U8PlaylistSize int64 = 8 << 20

type downloadedSegment struct {
	name string
	size int64
}

func decodeM3U8(body []byte) (m3u8.Playlist, m3u8.ListType, error) {
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	return m3u8.DecodeFrom(bytes.NewReader(extinfNoCommaRegex.ReplaceAll(body, []byte("$1,"))), true)
}

func DownloadM3U8(body *bytes.Reader, m3u8URL *url.URL, client *http.Client, anubisSolver AnubisSolver) (*os.File, error) {
	if body == nil {
		return nil, errors.New("missing m3u8 playlist")
	}
	ctx := lifecycle.ShutdownContext()
	if err := checkMediaSize(int64(body.Len()), maxM3U8PlaylistSize); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(limitMedia(ctx, body, maxM3U8PlaylistSize))
	if err != nil {
		return nil, fmt.Errorf("failed to read m3u8 playlist: %w", err)
	}
	file, _, err := spoolM3U8(ctx, raw, m3u8URL, client, anubisSolver, MaxBigVideoSize)
	return file, err
}

func spoolM3U8(ctx context.Context, raw []byte, m3u8URL *url.URL, client *http.Client, anubisSolver AnubisSolver, limit int64) (*os.File, func(), error) {
	playlistLimit := min(limit, maxM3U8PlaylistSize)
	mediaPlaylist, _, mediaURL, err := resolveM3U8Playlist(ctx, raw, m3u8URL, client, anubisSolver, playlistLimit)
	if err != nil {
		return nil, nil, err
	}

	segmentURLs := make([]string, 0, mediaPlaylist.Count())
	for _, segment := range mediaPlaylist.Segments {
		if segment == nil {
			continue
		}
		segmentURL, err := resolveM3U8Reference(mediaURL, segment.URI)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid m3u8 segment URL: %w", err)
		}
		segmentURLs = append(segmentURLs, segmentURL.String())
	}
	segmentCount := len(segmentURLs)
	if segmentCount == 0 {
		return nil, nil, errors.New("no segments found in media playlist")
	}

	type segmentResult struct {
		index   int
		segment downloadedSegment
		err     error
	}

	results := make(chan segmentResult)
	segmentFiles := make([]string, segmentCount)
	defer func() {
		for _, fileName := range segmentFiles {
			if fileName != "" {
				os.Remove(fileName)
			}
		}
	}()

	const maxConcurrentSegments = 4
	var wg sync.WaitGroup
	var next atomic.Int64

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for range min(maxConcurrentSegments, segmentCount) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				index := int(next.Add(1) - 1)
				if index >= segmentCount {
					return
				}
				segment, err := downloadSegment(ctx, segmentURLs[index], client, anubisSolver, limit)
				results <- segmentResult{index: index, segment: segment, err: err}
			}
		}()
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	var failedIndexes []int
	var sizeErr *FileTooLargeError
	var totalSize int64
	for result := range results {
		if result.err != nil {
			if sizeErr == nil && errors.As(result.err, &sizeErr) {
				cancel()
			}
			failedIndexes = append(failedIndexes, result.index)
			continue
		}
		segmentFiles[result.index] = result.segment.name
		if sizeErr == nil {
			totalSize += result.segment.size
			if totalSize > limit {
				sizeErr = NewFileTooLargeError(totalSize, limit)
				cancel()
			}
		}
	}
	if sizeErr != nil {
		return nil, nil, sizeErr
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	remainingFailures := 0
	var firstErr error
	for _, index := range failedIndexes {
		segment, err := downloadSegment(ctx, segmentURLs[index], client, anubisSolver, limit)
		if err != nil {
			if errors.As(err, &sizeErr) || ctx.Err() != nil {
				return nil, nil, err
			}
			remainingFailures++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		segmentFiles[index] = segment.name
		totalSize += segment.size
		if err := checkMediaSize(totalSize, limit); err != nil {
			return nil, nil, err
		}
	}

	if remainingFailures > 0 {
		return nil, nil, fmt.Errorf("%d/%d segments failed to download (first: %w)", remainingFailures, segmentCount, firstErr)
	}

	return mergeSegments(ctx, segmentFiles, totalSize, limit)
}

func ResolveM3U8Playlist(body []byte, baseURL *url.URL, client *http.Client, anubisSolver AnubisSolver) ([]byte, *url.URL, error) {
	_, mediaBody, mediaURL, err := resolveM3U8Playlist(lifecycle.ShutdownContext(), body, baseURL, client, anubisSolver, maxM3U8PlaylistSize)
	return mediaBody, mediaURL, err
}

func resolveM3U8Playlist(ctx context.Context, body []byte, baseURL *url.URL, client *http.Client, anubisSolver AnubisSolver, limit int64) (*m3u8.MediaPlaylist, []byte, *url.URL, error) {
	const maxMasterDepth = 8
	for depth := 0; ; depth++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		if err := checkMediaSize(int64(len(body)), limit); err != nil {
			return nil, nil, nil, err
		}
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
			body, baseURL, err = fetchM3U8Playlist(ctx, variantURL.String(), client, anubisSolver, limit)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("failed to fetch m3u8 variant: %w", err)
			}
		default:
			return nil, nil, nil, fmt.Errorf("unexpected m3u8 playlist type: %T", playlist)
		}
	}
}

func FetchM3U8Playlist(playlistURL string, client *http.Client, anubisSolver AnubisSolver) ([]byte, *url.URL, error) {
	return fetchM3U8Playlist(lifecycle.ShutdownContext(), playlistURL, client, anubisSolver, maxM3U8PlaylistSize)
}

func fetchM3U8Playlist(ctx context.Context, playlistURL string, client *http.Client, anubisSolver AnubisSolver, limit int64) ([]byte, *url.URL, error) {
	if client == nil {
		client = httpclient.SegmentClient
	}
	resp, err := requestCustomMedia(ctx, playlistURL, client)
	if err != nil {
		return nil, nil, err
	}
	body, err := openMediaResponse(ctx, playlistURL, resp, limit, client, anubisSolver)
	if err != nil {
		return nil, nil, err
	}
	defer body.Close()
	baseURL, err := m3u8ResponseURL(resp, playlistURL)
	if err != nil {
		return nil, nil, err
	}
	raw, err := io.ReadAll(body)
	return raw, baseURL, err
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
	ctx := lifecycle.ShutdownContext()
	body, baseURL, err := fetchM3U8Playlist(ctx, playlistURL, client, anubisSolver, maxM3U8PlaylistSize)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch m3u8 playlist: %w", err)
	}

	file, cleanup, err := spoolM3U8(ctx, body, baseURL, client, anubisSolver, MaxBigVideoSize)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to download m3u8 playlist: %w", err)
	}

	return file, cleanup, nil
}

func downloadSegment(ctx context.Context, segmentURL string, client *http.Client, anubisSolver AnubisSolver, limit int64) (downloadedSegment, error) {
	if client == nil {
		client = httpclient.StreamClient
	}
	type segment struct {
		file    downloadedSegment
		sizeErr *FileTooLargeError
	}
	result, err := httpclient.RetryWithBackoffContext(ctx,
		func(ctx context.Context) (segment, error) {
			file, err := spoolSegment(ctx, segmentURL, client, anubisSolver, limit)
			var sizeErr *FileTooLargeError
			if errors.As(err, &sizeErr) {
				return segment{sizeErr: sizeErr}, nil
			}
			return segment{file: file}, err
		},
		3, 500*time.Millisecond, 3*time.Second, 2,
	)
	if result.sizeErr != nil {
		return downloadedSegment{}, result.sizeErr
	}
	return result.file, err
}

func spoolSegment(ctx context.Context, segmentURL string, client *http.Client, solver AnubisSolver, limit int64) (downloadedSegment, error) {
	resp, err := requestCustomMedia(ctx, segmentURL, client)
	if err != nil {
		return downloadedSegment{}, err
	}
	body, err := openMediaResponse(ctx, segmentURL, resp, limit, client, solver)
	if err != nil {
		return downloadedSegment{}, err
	}
	defer body.Close()
	if err := CheckDiskSpace(body.contentLength); err != nil {
		return downloadedSegment{}, err
	}
	file, cleanup, err := spoolMedia(ctx, body, "*.ts")
	if err != nil {
		return downloadedSegment{}, err
	}
	info, statErr := file.Stat()
	if err := errors.Join(statErr, file.Close()); err != nil {
		cleanup()
		return downloadedSegment{}, err
	}
	return downloadedSegment{name: file.Name(), size: info.Size()}, nil
}

func mergeSegments(ctx context.Context, segmentFiles []string, totalSize, limit int64) (*os.File, func(), error) {
	listFile, err := os.CreateTemp("", "*.txt")
	if err != nil {
		return nil, nil, err
	}
	defer os.Remove(listFile.Name())
	defer listFile.Close()

	for _, segmentFile := range segmentFiles {
		if _, err := fmt.Fprintf(listFile, "file '%s'\n", strings.ReplaceAll(segmentFile, "'", `'\''`)); err != nil {
			return nil, nil, err
		}
	}
	if err := listFile.Close(); err != nil {
		return nil, nil, err
	}

	return muxMediaFile(ctx, ffmpeg.DefaultTimeout, "SmudgeLord*.mp4", totalSize, limit,
		"-f", "concat",
		"-safe", "0",
		"-i", listFile.Name(),
		"-c", "copy",
	)
}
