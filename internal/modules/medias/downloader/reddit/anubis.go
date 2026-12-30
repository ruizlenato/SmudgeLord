package reddit

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
)

var (
	anubisChallengeRegex  = regexp.MustCompile(`(?is)<script[^>]*\bid=["']anubis_challenge["'][^>]*>(.*?)</script>`)
	anubisBasePrefixRegex = regexp.MustCompile(`(?is)<script[^>]*\bid=["']anubis_base_prefix["'][^>]*>(.*?)</script>`)
)

func looksLikeBlockPage(htmlContent string) bool {
	return strings.Contains(htmlContent, "anubis_challenge") ||
		strings.Contains(strings.ToLower(htmlContent), "making sure you're not a bot") ||
		strings.Contains(htmlContent, "<title>403")
}

type anubisChallengeInfo struct {
	Algorithm   string
	Difficulty  int
	ChallengeID string
	RandomData  string
	PassURL     string
	Redir       string
}

func extractAnubisChallengeInfo(htmlContent string, challengeURL string) *anubisChallengeInfo {
	match := anubisChallengeRegex.FindStringSubmatch(htmlContent)
	if len(match) < 2 {
		return nil
	}

	payloadStr := html.UnescapeString(strings.TrimSpace(match[1]))
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(payloadStr), &payload); err != nil {
		return nil
	}

	rules, ok := payload["rules"].(map[string]interface{})
	if !ok {
		return nil
	}
	challenge, ok := payload["challenge"].(map[string]interface{})
	if !ok {
		return nil
	}

	algorithm := ""
	if v, ok := rules["algorithm"].(string); ok {
		algorithm = v
	}
	if algorithm == "" {
		if v, ok := challenge["method"].(string); ok {
			algorithm = v
		}
	}
	algorithm = strings.ToLower(strings.TrimSpace(algorithm))

	difficulty := 0
	if v, ok := rules["difficulty"].(float64); ok {
		difficulty = int(v)
	}
	if difficulty == 0 {
		if v, ok := challenge["difficulty"].(float64); ok {
			difficulty = int(v)
		}
	}

	challengeID := ""
	if v, ok := challenge["id"].(string); ok {
		challengeID = strings.TrimSpace(v)
	}

	randomData := ""
	if v, ok := challenge["randomData"].(string); ok {
		randomData = strings.TrimSpace(v)
	}

	if algorithm == "" || challengeID == "" || randomData == "" {
		return nil
	}

	basePrefix := ""
	if m := anubisBasePrefixRegex.FindStringSubmatch(htmlContent); len(m) >= 2 {
		basePrefix = strings.TrimSpace(html.UnescapeString(strings.Trim(m[1], "\"' ")))
	}

	prefix := basePrefix
	if prefix != "" && !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	prefix = strings.TrimRight(prefix, "/")

	u, _ := url.Parse(challengeURL)
	baseURL := ""
	if u != nil {
		baseURL = fmt.Sprintf("%s://%s", u.Scheme, u.Host)
	}

	passURL := fmt.Sprintf("%s%s/.within.website/x/cmd/anubis/api/pass-challenge", baseURL, prefix)

	redir := "/"
	if u != nil {
		redir = u.Path
		if u.RawQuery != "" {
			redir += "?" + u.RawQuery
		}
	}

	return &anubisChallengeInfo{
		Algorithm:   algorithm,
		Difficulty:  difficulty,
		ChallengeID: challengeID,
		RandomData:  randomData,
		PassURL:     passURL,
		Redir:       redir,
	}
}

func hasLeadingZeroHex(hash [32]byte, hexDigits int) bool {
	fullBytes := hexDigits / 2
	for i := 0; i < fullBytes; i++ {
		if hash[i] != 0 {
			return false
		}
	}
	if hexDigits%2 == 1 {
		return hash[fullBytes] < 0x10
	}
	return true
}

func solvePowChallenge(randomData string, difficulty int) (string, int, error) {
	if difficulty < 0 || difficulty > 64 {
		return "", 0, fmt.Errorf("invalid PoW difficulty: %d", difficulty)
	}

	prefixLen := len(randomData)
	buf := make([]byte, prefixLen, prefixLen+20)
	copy(buf, randomData)

	deadline := time.Now().Add(20 * time.Second)
	for nonce := 0; ; nonce++ {
		if nonce&4095 == 0 && !time.Now().Before(deadline) {
			break
		}

		candidate := strconv.AppendInt(buf[:prefixLen], int64(nonce), 10)
		hash := sha256.Sum256(candidate)
		if hasLeadingZeroHex(hash, difficulty) {
			return hex.EncodeToString(hash[:]), nonce, nil
		}
	}

	return "", 0, fmt.Errorf("PoW challenge not solved within timeout")
}

type replayAnubisBody struct {
	io.Reader
	io.Closer
}

func bufferAnubisResponse(response *http.Response, reader io.Reader, readBody func(io.Reader) ([]byte, error)) ([]byte, bool, error) {
	defer response.Body.Close()
	body, err := readBody(reader)
	if err != nil {
		return nil, false, err
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	response.ContentLength = int64(len(body))
	return body, len(body) != 0, nil
}

func inspectAnubisResponse(response *http.Response, streamMedia bool) ([]byte, bool, error) {
	if !streamMedia {
		return bufferAnubisResponse(response, response.Body, io.ReadAll)
	}
	const sniffBytes = 4096
	buffered := bufio.NewReaderSize(response.Body, sniffBytes)
	prefix, err := buffered.Peek(sniffBytes)
	if err != nil && !errors.Is(err, io.EOF) {
		response.Body.Close()
		return nil, false, err
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	sniffedType := http.DetectContentType(prefix)
	isHTML := strings.Contains(contentType, "html") || strings.HasPrefix(sniffedType, "text/html")
	isBlockText := strings.HasPrefix(sniffedType, "text/") && looksLikeBlockPage(string(prefix))
	if !isHTML && !isBlockText {
		response.Body = replayAnubisBody{Reader: buffered, Closer: response.Body}
		return nil, len(prefix) != 0, nil
	}
	const maxChallengePageSize = 1 << 20
	return bufferAnubisResponse(response, buffered, func(reader io.Reader) ([]byte, error) {
		body, err := io.ReadAll(io.LimitReader(reader, maxChallengePageSize+1))
		if err == nil && len(body) > maxChallengePageSize {
			return nil, fmt.Errorf("challenge HTML exceeds %d bytes", maxChallengePageSize)
		}
		return body, err
	})
}

func solveAnubisCore(targetURL string, client *http.Client, streamMedia bool) (*http.Response, error) {
	if client.Jar == nil {
		jar, _ := cookiejar.New(nil)
		client.Jar = jar
	}

	req, err := http.NewRequest("GET", targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	for k, v := range downloader.GenericHeaders {
		req.Header.Set(k, v)
	}

	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get challenge page: %w", err)
	}

	body, _, err := inspectAnubisResponse(response, streamMedia)
	if err != nil {
		return nil, fmt.Errorf("failed to read challenge page: %w", err)
	}

	if !looksLikeBlockPage(string(body)) {
		return response, nil
	}
	response.Body.Close()
	return completeAnubisChallenge(req, client, body, func(response *http.Response) ([]byte, bool, error) {
		return inspectAnubisResponse(response, streamMedia)
	}, func(body []byte) bool {
		return looksLikeBlockPage(string(body))
	}, streamMedia)
}

func completeAnubisChallenge(req *http.Request, client *http.Client, body []byte, inspect func(*http.Response) ([]byte, bool, error), isBlockPage func([]byte) bool, rejectFinalHTML bool) (*http.Response, error) {
	info := extractAnubisChallengeInfo(string(body), req.URL.String())
	if info == nil {
		return nil, fmt.Errorf("failed to extract anubis challenge info")
	}

	if info.Algorithm != "fast" && info.Algorithm != "slow" {
		return nil, fmt.Errorf("unsupported algorithm: %s", info.Algorithm)
	}

	responseHash, nonce, err := solvePowChallenge(info.RandomData, info.Difficulty)
	if err != nil {
		return nil, fmt.Errorf("failed to solve PoW: %w", err)
	}

	elapsedMs := 100

	passURL := fmt.Sprintf("%s?id=%s&response=%s&nonce=%d&redir=%s&elapsedTime=%d",
		info.PassURL,
		url.QueryEscape(info.ChallengeID),
		url.QueryEscape(responseHash),
		nonce,
		url.QueryEscape(info.Redir),
		elapsedMs,
	)

	passReq, err := http.NewRequestWithContext(req.Context(), http.MethodGet, passURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create pass request: %w", err)
	}
	passReq.Header = req.Header.Clone()

	passResp, err := client.Do(passReq)
	if err != nil {
		return nil, fmt.Errorf("failed to pass challenge: %w", err)
	}

	passBody, nonEmpty, err := inspect(passResp)
	if err != nil {
		return nil, fmt.Errorf("failed to read pass response: %w", err)
	}

	if passResp.StatusCode == http.StatusOK && nonEmpty && !isBlockPage(passBody) {
		return passResp, nil
	}
	passResp.Body.Close()

	finalResp, err := client.Do(req.Clone(req.Context()))
	if err != nil {
		return nil, fmt.Errorf("failed to get final response: %w", err)
	}

	finalBody, _, err := inspect(finalResp)
	if err != nil {
		return nil, fmt.Errorf("failed to read final response: %w", err)
	}
	if rejectFinalHTML && finalBody != nil {
		finalResp.Body.Close()
		return nil, errors.New("final response is an HTML or Anubis block page, not media")
	}
	return finalResp, nil
}

func looksLikeThumbnailBlockPage(body []byte) bool {
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")))
	if http.DetectContentType(body) != "text/html; charset=utf-8" {
		return false
	}
	page := string(body)
	lower := strings.ToLower(page)
	return looksLikeBlockPage(page) || strings.Contains(lower, "anubis") || strings.Contains(lower, "block_page")
}

func fetchAnubisThumbnail(req *http.Request, client *http.Client) (*http.Response, error) {
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if response.ContentLength > downloader.MaxThumbnailBytes {
		return response, nil
	}
	const prefixSize = 512
	reader := bufio.NewReaderSize(io.LimitReader(response.Body, downloader.MaxThumbnailBytes+1), prefixSize)
	prefix, err := reader.Peek(prefixSize)
	if err != nil && !errors.Is(err, io.EOF) {
		response.Body.Close()
		return nil, err
	}
	if !looksLikeThumbnailBlockPage(prefix) {
		response.Body = replayAnubisBody{Reader: reader, Closer: response.Body}
		return response, nil
	}
	body, err := downloader.ReadThumbnailBody(reader)
	response.Body.Close()
	if err != nil {
		return nil, err
	}
	return completeAnubisChallenge(req, client, body, func(response *http.Response) ([]byte, bool, error) {
		return bufferAnubisResponse(response, response.Body, downloader.ReadThumbnailBody)
	}, looksLikeThumbnailBlockPage, false)
}

func solveAnubisChallengeForURL(challengeURL string, client *http.Client) (*http.Response, error) {
	return solveAnubisCore(challengeURL, client, false)
}

func (h *Handler) anubisSolver() downloader.AnubisSolver {
	return func(mediaURL string, client *http.Client) (*http.Response, error) {
		return solveAnubisCore(mediaURL, client, true)
	}
}
