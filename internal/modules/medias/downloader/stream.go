package downloader

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
)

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
		client = httpclient.StreamClient
	}

	req, err := http.NewRequestWithContext(lifecycle.ShutdownContext(), "GET", mediaURL, nil)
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
