package downloader

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/images"
)

const MaxThumbnailBytes = 10 * 1024 * 1024

type ThumbnailOptions struct {
	Filename string
	Headers  map[string]string
	Client   *http.Client
	Fetch    func(*http.Request, *http.Client) (*http.Response, error)
}

func FetchThumbnail(ctx context.Context, mediaURL string, opts ThumbnailOptions) (gotgbot.InputFile, error) {
	if strings.TrimSpace(mediaURL) == "" {
		return nil, fmt.Errorf("missing thumbnail URL")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	headers := opts.Headers
	if headers == nil {
		headers = GenericHeaders
	}
	client := opts.Client
	if client == nil {
		client = httpclient.ThumbnailClient
	}
	resp, err := fetchThumbnailResponse(ctx, mediaURL, opts, headers, client)
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("missing thumbnail response body")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected thumbnail status %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxThumbnailBytes {
		return nil, fmt.Errorf("thumbnail exceeds %d bytes", MaxThumbnailBytes)
	}
	body, err := ReadThumbnailBody(resp.Body)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkThumbnailContentType(body, resp.Header.Get("Content-Type")); err != nil {
		return nil, err
	}
	jpeg, err := images.ResizeThumbnail(body)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	filename := opts.Filename
	if filename == "" {
		filename = "thumbnail.jpg"
	} else if !strings.HasSuffix(strings.ToLower(filename), ".jpg") && !strings.HasSuffix(strings.ToLower(filename), ".jpeg") {
		filename += ".jpg"
	}
	return InputFileFromBytes(filename, jpeg), nil
}

func fetchThumbnailResponse(ctx context.Context, mediaURL string, opts ThumbnailOptions, headers map[string]string, client *http.Client) (*http.Response, error) {
	if opts.Fetch != nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediaURL, nil)
		if err != nil {
			return nil, err
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		return opts.Fetch(req, client)
	}

	params := httpclient.RequestParams{Method: http.MethodGet, Headers: headers}
	if opts.Headers == nil {
		params.Cookies = map[string]string{"use_hls": "on", "hide_hls_notification": "on"}
	}
	retry := DefaultRetryCaller()
	retry.Caller = &httpclient.HTTPCaller{Client: client}
	return retry.RequestContext(ctx, mediaURL, params)
}

func ReadThumbnailBody(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, MaxThumbnailBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > MaxThumbnailBytes {
		return nil, fmt.Errorf("thumbnail exceeds %d bytes", MaxThumbnailBytes)
	}
	return body, nil
}

func checkThumbnailContentType(body []byte, header string) error {
	detected := http.DetectContentType(body)
	switch detected {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return fmt.Errorf("unsupported thumbnail format %s", detected)
	}
	if header == "" {
		return nil
	}
	declared, _, err := mime.ParseMediaType(header)
	if err != nil {
		return fmt.Errorf("invalid thumbnail content type: %w", err)
	}
	switch declared {
	case "application/octet-stream", "binary/octet-stream":
		return nil
	case "image/jpg", "image/pjpeg":
		declared = "image/jpeg"
	case "image/x-png":
		declared = "image/png"
	}
	if declared != detected {
		return fmt.Errorf("thumbnail content type %s does not match %s", declared, detected)
	}
	return nil
}
