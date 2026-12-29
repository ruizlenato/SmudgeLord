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

func solveAnubisCore(targetURL string, client *http.Client) (body []byte, statusCode int, contentType string, requestURL *url.URL, err error) {
	if client.Jar == nil {
		jar, _ := cookiejar.New(nil)
		client.Jar = jar
	}

	req, err := http.NewRequest("GET", targetURL, nil)
	if err != nil {
		return nil, 0, "", nil, fmt.Errorf("failed to create request: %w", err)
	}
	for k, v := range downloader.GenericHeaders {
		req.Header.Set(k, v)
	}

	response, err := client.Do(req)
	if err != nil {
		return nil, 0, "", nil, fmt.Errorf("failed to get challenge page: %w", err)
	}

	body, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		return nil, 0, "", nil, fmt.Errorf("failed to read challenge page: %w", err)
	}

	if !looksLikeBlockPage(string(body)) {
		reqURL := response.Request.URL
		if reqURL == nil {
			reqURL, _ = url.Parse(targetURL)
		}
		return body, response.StatusCode, response.Header.Get("Content-Type"), reqURL, nil
	}

	return completeAnubisChallenge(req, client, body, io.ReadAll, func(body []byte) bool {
		return looksLikeBlockPage(string(body))
	})
}

func completeAnubisChallenge(req *http.Request, client *http.Client, body []byte, readBody func(io.Reader) ([]byte, error), isBlockPage func([]byte) bool) ([]byte, int, string, *url.URL, error) {
	targetURL := req.URL.String()
	info := extractAnubisChallengeInfo(string(body), targetURL)
	if info == nil {
		return nil, 0, "", nil, fmt.Errorf("failed to extract anubis challenge info")
	}

	if info.Algorithm != "fast" && info.Algorithm != "slow" {
		return nil, 0, "", nil, fmt.Errorf("unsupported algorithm: %s", info.Algorithm)
	}

	responseHash, nonce, err := solvePowChallenge(info.RandomData, info.Difficulty)
	if err != nil {
		return nil, 0, "", nil, fmt.Errorf("failed to solve PoW: %w", err)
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
		return nil, 0, "", nil, fmt.Errorf("failed to create pass request: %w", err)
	}
	passReq.Header = req.Header.Clone()

	passResp, err := client.Do(passReq)
	if err != nil {
		return nil, 0, "", nil, fmt.Errorf("failed to pass challenge: %w", err)
	}

	passBody, err := readBody(passResp.Body)
	passResp.Body.Close()
	if err != nil {
		return nil, 0, "", nil, fmt.Errorf("failed to read pass response: %w", err)
	}

	if passResp.StatusCode == http.StatusOK && len(passBody) > 0 && !isBlockPage(passBody) {
		reqURL := req.URL
		if passResp.Request != nil && passResp.Request.URL != nil {
			reqURL = passResp.Request.URL
		}
		return passBody, passResp.StatusCode, passResp.Header.Get("Content-Type"), reqURL, nil
	}

	req2 := req.Clone(req.Context())

	finalResp, err := client.Do(req2)
	if err != nil {
		return nil, 0, "", nil, fmt.Errorf("failed to get final response: %w", err)
	}

	finalBody, err := readBody(finalResp.Body)
	finalResp.Body.Close()
	if err != nil {
		return nil, 0, "", nil, fmt.Errorf("failed to read final response: %w", err)
	}

	return finalBody, finalResp.StatusCode, finalResp.Header.Get("Content-Type"), req2.URL, nil
}

type bufferedAnubisBody struct {
	io.Reader
	io.Closer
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
		response.Body = bufferedAnubisBody{Reader: reader, Closer: response.Body}
		return response, nil
	}
	body, err := downloader.ReadThumbnailBody(reader)
	response.Body.Close()
	if err != nil {
		return nil, err
	}
	body, status, contentType, _, err := completeAnubisChallenge(req, client, body, downloader.ReadThumbnailBody, looksLikeThumbnailBlockPage)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode:    status,
		Header:        http.Header{"Content-Type": {contentType}},
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}

func solveAnubisChallengeForURL(challengeURL string, client *http.Client) (*http.Response, error) {
	body, statusCode, contentType, reqURL, err := solveAnubisCore(challengeURL, client)
	if err != nil {
		return nil, err
	}

	return &http.Response{
		StatusCode: statusCode,
		Header:     http.Header{"Content-Type": []string{contentType}},
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    &http.Request{URL: reqURL},
	}, nil
}

func (h *Handler) anubisSolver() downloader.AnubisSolver {
	return func(mediaURL string, c *http.Client) ([]byte, error) {
		fetchInfo, err := solveAnubisMediaForURL(mediaURL, c)
		if err != nil {
			return nil, err
		}
		return fetchInfo.Body, nil
	}
}

func solveAnubisMediaForURL(mediaURL string, client *http.Client) (*downloader.FetchInfo, error) {
	body, statusCode, contentType, _, err := solveAnubisCore(mediaURL, client)
	if err != nil {
		return nil, err
	}

	return &downloader.FetchInfo{
		Body:        body,
		StatusCode:  statusCode,
		ContentType: contentType,
	}, nil
}
