// Package downloader provides the shared media download interface and helpers.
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
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ruizlenato/smudgelord/internal/utils"
)

func SetShutdownContext(ctx context.Context) {
	utils.SetShutdownContext(ctx)
}

func ShutdownContext() context.Context {
	return utils.ShutdownContext()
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

type FetchInfo struct {
	Body        []byte
	StatusCode  int
	ContentType string
}

type AnubisSolver func(mediaURL string, client *http.Client) ([]byte, error)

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
