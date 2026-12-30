// Package downloader provides the shared media download interface and helpers.
package downloader

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
)

const maxInMemoryMediaSize int64 = 16 << 20

func IsTerminalPageStatus(code int) bool {
	return code >= http.StatusBadRequest && code < http.StatusInternalServerError && code != http.StatusRequestTimeout
}

func NewRetryCaller(maxAttempts int, startDelay, maxDelay time.Duration) *httpclient.RetryCaller {
	return &httpclient.RetryCaller{
		Caller:       httpclient.DefaultHTTPCaller,
		MaxAttempts:  maxAttempts,
		ExponentBase: 2,
		StartDelay:   startDelay,
		MaxDelay:     maxDelay,
	}
}

func DefaultRetryCaller() *httpclient.RetryCaller {
	return NewRetryCaller(3, time.Second, 5*time.Second)
}

func LongRetryCaller() *httpclient.RetryCaller {
	return NewRetryCaller(3, 5*time.Second, 10*time.Second)
}

func FetchURLStreamResponse(media string) (io.ReadCloser, *http.Response, error) {
	ctx := lifecycle.ShutdownContext()
	response, err := requestURLStream(ctx, media)
	if err != nil {
		return nil, nil, err
	}
	body, err := openMediaResponse(ctx, media, response, MaxBigVideoSize, nil, nil)
	if err != nil {
		return nil, nil, err
	}
	if err := CheckDiskSpace(response.ContentLength); err != nil {
		body.Close()
		return nil, nil, err
	}
	response.Body = body
	return body, response, nil
}

func requestURLStream(ctx context.Context, media string) (*http.Response, error) {
	return DefaultRetryCaller().RequestContext(ctx, media, httpclient.RequestParams{
		Method:  http.MethodGet,
		Headers: GenericHeaders,
		Cookies: map[string]string{
			"use_hls":               "on",
			"hide_hls_notification": "on",
		},
	})
}

func FetchSizeFromURL(mediaURL string) (int64, error) {
	retryCaller := NewRetryCaller(2, 500*time.Millisecond, 2*time.Second)
	response, err := retryCaller.RequestContext(lifecycle.ShutdownContext(), mediaURL, httpclient.RequestParams{
		Method:  "HEAD",
		Headers: GenericHeaders,
	})
	if err != nil {
		return -1, fmt.Errorf("head request error: %w", err)
	}
	if response == nil {
		return -1, fmt.Errorf("missing HEAD response for %s", mediaURL)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return -1, &HTTPStatusError{Code: response.StatusCode, URL: mediaURL}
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
	ctx := lifecycle.ShutdownContext()
	response, err := requestURLStream(ctx, media)
	if err != nil {
		return nil, err
	}
	if response != nil && response.Body != nil {
		defer func() { _ = response.Body.Close() }()
	}
	return readHTTPMediaBytes(ctx, media, response, maxInMemoryMediaSize, maxM3U8PlaylistSize)
}

func readHTTPMediaBytes(ctx context.Context, media string, response *http.Response, limit, playlistLimit int64) ([]byte, error) {
	body, err := openMediaResponse(ctx, media, response, limit, nil, nil)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	buffered, baseURL, playlist, err := sniffHTTPMedia(body, media)
	if err != nil {
		return nil, err
	}
	if !playlist {
		data, err := io.ReadAll(buffered)
		if err != nil {
			return nil, err
		}
		return data, nil
	}
	file, cleanup, err := spoolHTTPPlaylist(ctx, buffered, body, baseURL, nil, nil, limit, playlistLimit)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	data, err := io.ReadAll(limitMedia(ctx, file, limit))
	if err != nil {
		return nil, err
	}
	return data, nil
}

type AnubisSolver func(mediaURL string, client *http.Client) (*http.Response, error)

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
	body, resp, err := FetchWithClientAndResponse(mediaURL, client, anubisSolver)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	return body, err
}

func FetchWithClientAndResponse(mediaURL string, client *http.Client, anubisSolver AnubisSolver) ([]byte, *http.Response, error) {
	if client == nil {
		client = httpclient.SegmentClient
	}

	ctx := lifecycle.ShutdownContext()
	req, err := http.NewRequestWithContext(ctx, "GET", mediaURL, nil)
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
			solved, solveErr := anubisSolver(mediaURL, mediaClientWithLimit(ctx, client, maxInMemoryMediaSize))
			if solveErr != nil {
				return nil, nil, solveErr
			}
			if solved == nil || solved.Body == nil {
				return nil, nil, fmt.Errorf("missing media response body")
			}
			defer solved.Body.Close()
			if err := checkMediaSize(solved.ContentLength, maxInMemoryMediaSize); err != nil {
				return nil, nil, err
			}
			solvedBody, err := io.ReadAll(limitMedia(ctx, solved.Body, maxInMemoryMediaSize))
			return solvedBody, solved, err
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

func ResolveRedirect(client *http.Client, targetURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(lifecycle.ShutdownContext(), http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	return httpclient.RetryWithBackoffContext(req.Context(), func(ctx context.Context) (*http.Response, error) { return client.Do(req.Clone(ctx)) }, 3, time.Second, 5*time.Second, 2)
}
