package downloader

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
)

const mediaTempPattern = "smudgelord-media-*"

func hasM3U8Header(data []byte) bool {
	head := data[:min(len(data), 64)]
	head = bytes.TrimPrefix(head, []byte{0xEF, 0xBB, 0xBF})
	head = bytes.TrimSpace(head)
	return bytes.HasPrefix(head, []byte("#EXTM3U"))
}

func checkMediaSize(size, limit int64) error {
	if size > limit {
		return NewFileTooLargeError(size, limit)
	}
	return nil
}

type limitedMediaReader struct {
	ctx       context.Context
	reader    io.Reader
	limit     int64
	remaining int64
}

func limitMedia(ctx context.Context, reader io.Reader, limit int64) *limitedMediaReader {
	return &limitedMediaReader{ctx: ctx, reader: reader, limit: limit, remaining: limit}
}

func (r *limitedMediaReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.remaining < 0 {
		return 0, NewFileTooLargeError(r.limit+1, r.limit)
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining+1]
	}
	n, err := r.reader.Read(p)
	r.remaining -= int64(n)
	if r.remaining < 0 {
		return n - 1, NewFileTooLargeError(r.limit+1, r.limit)
	}
	if ctxErr := r.ctx.Err(); ctxErr != nil {
		return n, ctxErr
	}
	return n, err
}

type mediaBody struct {
	io.Reader
	close         func() error
	contentLength int64
	contentType   string
	responseURL   *url.URL
}

func (r *mediaBody) Close() error { return r.close() }

func limitMediaBody(ctx context.Context, body io.ReadCloser, limit int64) *mediaBody {
	closeBody := sync.OnceValue(body.Close)
	stop := context.AfterFunc(ctx, func() { _ = closeBody() })
	return &mediaBody{
		Reader: limitMedia(ctx, body, limit),
		close: func() error {
			stop()
			return closeBody()
		},
	}
}

func tempFileCleanup(file *os.File) func() {
	return func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}
}

func spoolMedia(ctx context.Context, reader io.Reader, pattern string) (*os.File, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	file, err := os.CreateTemp("", pattern)
	if err != nil {
		return nil, nil, err
	}
	cleanup := tempFileCleanup(file)
	n, err := io.Copy(file, reader)
	if err == nil && n == 0 {
		err = errors.New("empty media response")
	}
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return file, cleanup, nil
}

func SpoolToTempFile(r io.ReadCloser) (*os.File, func(), error) {
	return SpoolMediaStream(lifecycle.ShutdownContext(), r, -1)
}

func SpoolMediaStream(ctx context.Context, r io.ReadCloser, size int64) (*os.File, func(), error) {
	return spoolMediaStream(ctx, r, size, MaxBigVideoSize)
}

func spoolMediaStream(ctx context.Context, r io.ReadCloser, size, limit int64) (*os.File, func(), error) {
	body := limitMediaBody(ctx, r, limit)
	defer body.Close()
	if err := checkMediaSize(size, limit); err != nil {
		return nil, nil, err
	}
	if err := CheckDiskSpace(size); err != nil {
		return nil, nil, err
	}
	return spoolMedia(ctx, body, mediaTempPattern)
}

func SpoolBytesToTempFile(data []byte) (*os.File, func(), error) {
	return SpoolMediaStream(lifecycle.ShutdownContext(), io.NopCloser(bytes.NewReader(data)), int64(len(data)))
}

func requestCustomMedia(ctx context.Context, mediaURL string, client *http.Client) (*http.Response, error) {
	return (httpclient.HTTPCaller{Client: client}).CallContext(ctx, mediaURL, httpclient.RequestParams{
		Method:  http.MethodGet,
		Headers: GenericHeaders,
	})
}

type mediaLimitTransport struct {
	ctx       context.Context
	transport http.RoundTripper
	limit     int64
}

func hasRedirectLocation(response *http.Response) bool {
	switch response.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return response.Header.Get("Location") != ""
	default:
		return false
	}
}

func (t mediaLimitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.ctx.Err(); err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, err
	}
	ctx, cancel := context.WithCancel(req.Context())
	stop := context.AfterFunc(t.ctx, cancel)
	finish := func() {
		stop()
		cancel()
	}
	response, err := t.transport.RoundTrip(req.WithContext(ctx))
	if err != nil || response == nil || response.Body == nil {
		finish()
		return response, err
	}
	if response.Request == nil {
		response.Request = req
	}
	if !hasRedirectLocation(response) {
		if err := checkMediaSize(response.ContentLength, t.limit); err != nil {
			response.Body.Close()
			finish()
			return nil, err
		}
	}
	body := limitMediaBody(ctx, response.Body, t.limit)
	response.Body = &mediaBody{
		Reader: body,
		close: func() error {
			defer finish()
			return body.Close()
		},
	}
	return response, nil
}

func mediaClientWithLimit(ctx context.Context, client *http.Client, limit int64) *http.Client {
	cloned := *client
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	cloned.Transport = mediaLimitTransport{ctx: ctx, transport: transport, limit: limit}
	return &cloned
}

func openMediaResponse(ctx context.Context, mediaURL string, response *http.Response, limit int64, client *http.Client, solver AnubisSolver) (*mediaBody, error) {
	if response == nil || response.Body == nil {
		return nil, errors.New("missing media response body")
	}
	body := limitMediaBody(ctx, response.Body, limit)
	response.Body = body
	body.contentLength = response.ContentLength
	body.contentType = response.Header.Get("Content-Type")
	if response.Request != nil {
		body.responseURL = response.Request.URL
	}
	if err := ctx.Err(); err != nil {
		body.Close()
		return nil, err
	}
	statusOK := response.StatusCode >= 200 && response.StatusCode < 300
	if statusOK {
		if err := checkMediaSize(response.ContentLength, limit); err != nil {
			body.Close()
			return nil, err
		}
	}
	if client != nil && (statusOK || solver != nil) {
		buffered := bufio.NewReaderSize(body.Reader, 500)
		prefix, err := buffered.Peek(500)
		if statusOK && err != nil && !errors.Is(err, io.EOF) {
			body.Close()
			return nil, err
		}
		if isAnubisChallenge(prefix) {
			body.Close()
			if solver == nil {
				return nil, fmt.Errorf("received Anubis challenge page for %s", mediaURL)
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			solved, err := solver(mediaURL, mediaClientWithLimit(ctx, client, limit))
			if ctxErr := ctx.Err(); ctxErr != nil {
				if solved != nil && solved.Body != nil {
					solved.Body.Close()
				}
				return nil, ctxErr
			}
			if err != nil {
				if solved != nil && solved.Body != nil {
					solved.Body.Close()
				}
				return nil, err
			}
			solvedBody, err := openMediaResponse(ctx, mediaURL, solved, limit, nil, nil)
			if err == nil && solvedBody.responseURL == nil {
				solvedBody.responseURL = body.responseURL
			}
			return solvedBody, err
		}
		reader := io.Reader(bytes.NewReader(prefix))
		if err == nil {
			reader = io.MultiReader(reader, body.Reader)
		}
		body.Reader = reader
	}
	if !statusOK {
		body.Close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, &HTTPStatusError{Code: response.StatusCode, URL: mediaURL}
	}
	return body, nil
}

func FetchStreamWithClient(mediaURL string, client *http.Client, solver AnubisSolver) (*os.File, func(), error) {
	return fetchStreamWithClient(lifecycle.ShutdownContext(), mediaURL, client, solver, MaxBigVideoSize)
}

func fetchStreamWithClient(ctx context.Context, mediaURL string, client *http.Client, solver AnubisSolver, limit int64) (*os.File, func(), error) {
	if client == nil {
		client = httpclient.StreamClient
	}
	response, err := requestCustomMedia(ctx, mediaURL, client)
	if err != nil {
		return nil, nil, err
	}
	if response != nil && response.Body != nil {
		defer func() { _ = response.Body.Close() }()
	}
	return spoolHTTPMedia(ctx, mediaURL, response, client, solver, limit)
}

func SpoolMediaResponse(ctx context.Context, mediaURL string, response *http.Response) (*os.File, func(), error) {
	return spoolHTTPMedia(ctx, mediaURL, response, nil, nil, MaxBigVideoSize)
}

func spoolHTTPMedia(ctx context.Context, mediaURL string, response *http.Response, client *http.Client, solver AnubisSolver, limit int64) (*os.File, func(), error) {
	body, err := openMediaResponse(ctx, mediaURL, response, limit, client, solver)
	if err != nil {
		return nil, nil, err
	}
	defer body.Close()
	buffered, baseURL, playlist, err := sniffHTTPMedia(body, mediaURL)
	if err != nil {
		return nil, nil, err
	}
	if playlist {
		return spoolHTTPPlaylist(ctx, buffered, body, baseURL, client, solver, limit, min(limit, maxM3U8PlaylistSize))
	}
	if err := CheckDiskSpace(body.contentLength); err != nil {
		return nil, nil, err
	}
	return spoolMedia(ctx, buffered, mediaTempPattern)
}

func (body *mediaBody) baseURL(mediaURL string) (*url.URL, error) {
	if body.responseURL != nil {
		return body.responseURL, nil
	}
	return url.Parse(mediaURL)
}

func sniffHTTPMedia(body *mediaBody, mediaURL string) (io.Reader, *url.URL, bool, error) {
	baseURL, err := body.baseURL(mediaURL)
	if err != nil {
		return nil, nil, false, err
	}
	contentType := strings.ToLower(body.contentType)
	if strings.Contains(contentType, "mpegurl") || strings.HasSuffix(strings.ToLower(baseURL.Path), ".m3u8") {
		return body, baseURL, true, nil
	}
	buffered := bufio.NewReaderSize(body, 64)
	prefix, err := buffered.Peek(64)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, false, err
	}
	var reader io.Reader = bytes.NewReader(prefix)
	if err == nil {
		reader = io.MultiReader(reader, body)
	}
	return reader, baseURL, hasM3U8Header(prefix), nil
}

func spoolHTTPPlaylist(ctx context.Context, reader io.Reader, body *mediaBody, baseURL *url.URL, client *http.Client, solver AnubisSolver, limit, playlistLimit int64) (*os.File, func(), error) {
	if err := checkMediaSize(body.contentLength, playlistLimit); err != nil {
		return nil, nil, err
	}
	raw, err := io.ReadAll(limitMedia(ctx, reader, playlistLimit))
	body.Close()
	if err != nil {
		return nil, nil, err
	}
	return spoolM3U8(ctx, raw, baseURL, client, solver, limit)
}

func FetchStreamFromURL(media string) (io.ReadCloser, func(), error) {
	ctx := lifecycle.ShutdownContext()
	response, err := requestURLStream(ctx, media)
	if err != nil {
		return nil, nil, err
	}
	if response != nil && response.Body != nil {
		defer func() { _ = response.Body.Close() }()
	}
	file, cleanup, err := SpoolMediaResponse(ctx, media, response)
	if err != nil {
		return nil, nil, err
	}
	return file, cleanup, nil
}
