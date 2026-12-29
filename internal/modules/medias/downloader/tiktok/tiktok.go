// Package tiktok implements a TikTok media downloader.
package tiktok

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/images"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

var (
	challengeScriptRegex = regexp.MustCompile(`(?is)<(?:script|p)[^>]*id=["']cs["'][^>]*class=["']([^"']+)["'][^>]*>`)
	challengeCookieRegex = regexp.MustCompile(`(?is)<(?:script|p)[^>]*id=["']wci["'][^>]*class=["']([^"']+)["'][^>]*>`)
	rciCookieRegex       = regexp.MustCompile(`(?is)<(?:script|p)[^>]*id=["']rci["'][^>]*class=["']([^"']+)["'][^>]*>`)
	rciValueRegex        = regexp.MustCompile(`(?is)<(?:script|p)[^>]*id=["']rs["'][^>]*class=["']([^"']+)["'][^>]*>`)
	universalDataRegex   = regexp.MustCompile(`(?s)<script[^>]*id="__UNIVERSAL_DATA_FOR_REHYDRATION__"[^>]*>([\s\S]*?)</script>`)
	tikTokPostIDRegex    = regexp.MustCompile(`/(?:video|photo|v)/(\d+)`)
	ogURLRegex           = regexp.MustCompile(`(?is)<meta[^>]+property=["']og:url["'][^>]+content=["']([^"']+)["']`)
	canonicalRegex       = regexp.MustCompile(`(?is)<link[^>]+rel=["']canonical["'][^>]+href=["']([^"']+)["']`)

	tikwmAPIURL = "https://tikwm.com/api/"

	tikwmHTTPClient  = &http.Client{Timeout: 30 * time.Second}
	refererTransport = &http.Transport{MaxConnsPerHost: 10}
)

func (h *Handler) fetchTikTokDataTikWM() TikTokData {
	form := url.Values{}
	form.Set("url", fmt.Sprintf("https://www.tiktok.com/@_/video/%s", h.postID))

	resp, err := tikwmHTTPClient.PostForm(tikwmAPIURL, form)
	if err != nil {
		slog.Debug("TikTok: TikWM request failed", "Post", h.postID, "Error", err)
		return nil
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		slog.Debug("TikTok: TikWM read failed", "Post", h.postID, "Error", err)
		return nil
	}

	var tikwmResp tikwmResponse
	if err := json.Unmarshal(body, &tikwmResp); err != nil {
		slog.Debug("TikTok: TikWM JSON decode failed", "Post", h.postID, "Error", err)
		return nil
	}

	if tikwmResp.Code != 0 || tikwmResp.Data == nil {
		slog.Debug("TikTok: TikWM API error", "Post", h.postID, "Code", tikwmResp.Code, "Msg", tikwmResp.Msg)
		return nil
	}

	if tikwmResp.Data.Play == "" {
		slog.Debug("TikTok: TikWM empty play URL", "Post", h.postID)
		return nil
	}

	slog.Debug("TikTok: TikWM API success", "Post", h.postID)
	return h.convertTikWMData(tikwmResp.Data)
}

func (h *Handler) convertTikWMData(data *tikwmData) TikTokData {
	nickname := ""
	if data.Author != nil {
		nickname = data.Author.Nickname
	}
	uniqueID := ""
	if data.Author != nil {
		uniqueID = data.Author.UniqueID
	}

	return TikTokData(&struct {
		AwemeList []Aweme `json:"aweme_list"`
	}{
		AwemeList: []Aweme{
			{
				AwemeID: data.ID,
				Desc:    &data.Title,
				Author: Author{
					Nickname: &nickname,
					UniqueID: uniqueID,
				},
				Video: Video{
					PlayAddr: PlayAddr{
						URLList: []string{data.Play},
					},
				},
			},
		},
	})
}

func getRandomDeviceID() string {
	const minID, maxID = 7250000000000000000, 7325099899999994577
	return strconv.FormatInt(minID+rand.Int63n(maxID-minID), 10)
}

func generateRandomHex(length int) string {
	const hexChars = "0123456789abcdef"
	result := make([]byte, length)
	for i := range result {
		result[i] = hexChars[rand.Intn(len(hexChars))]
	}
	return string(result)
}

func Handle(text string, _ downloader.Options) downloader.PostInfo {
	handler := &Handler{}
	if !handler.setPostID(text) {
		return downloader.PostInfo{}
	}

	if postInfo, err := downloader.GetMediaCache(handler.postID); err == nil {
		return postInfo
	}

	if tikTokData := handler.getTikTokData(); tikTokData != nil {
		author := tikTokData.AwemeList[0].Author
		handler.username = author.UniqueID
		if author.Nickname != nil && *author.Nickname != "" {
			handler.username = *author.Nickname
		}
		if handler.username == "" {
			handler.username = "tiktok"
		}

		postInfo := downloader.PostInfo{
			ID:      handler.postID,
			Caption: getCaption(tikTokData),
		}

		var cleanup func()

		if slices.Contains([]int{2, 68, 150}, tikTokData.AwemeList[0].AwemeType) {
			postInfo.Medias, cleanup, postInfo.Incomplete = handler.handleImages(tikTokData)
		} else {
			postInfo.Medias, cleanup = handler.handleVideo(tikTokData)
		}
		postInfo.Cleanup = downloader.CombineCleanups(cleanup)
		return postInfo
	}

	if handler.mediaUnavailable {
		return downloader.NewUnavailablePostInfo(handler.postID)
	}

	slog.Debug("TikTok: All extraction methods failed")
	return downloader.NewNoMediaPostInfo(handler.postID)
}

func (h *Handler) setPostID(url string) bool {
	if matches := tikTokPostIDRegex.FindStringSubmatch(url); len(matches) > 1 {
		h.postID = matches[1]
		return true
	}

	const maxResolveAttempts = 2
	for attempt := 1; attempt <= maxResolveAttempts; attempt++ {
		retryCaller := &httpclient.RetryCaller{
			Caller:       httpclient.DefaultHTTPCaller,
			MaxAttempts:  2,
			ExponentBase: 2,
			StartDelay:   250 * time.Millisecond,
			MaxDelay:     1 * time.Second,
		}

		response, err := retryCaller.Request(url, httpclient.RequestParams{
			Method:    "GET",
			Redirects: 10,
			Headers: map[string]string{
				"User-Agent": WebUserAgent,
				"Accept":     "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
				"Referer":    "https://www.tiktok.com/",
			},
		})
		if err != nil {
			continue
		}

		resolvedURL := ""
		if response.Request != nil && response.Request.URL != nil {
			resolvedURL = response.Request.URL.String()
		}

		if matches := tikTokPostIDRegex.FindStringSubmatch(resolvedURL); len(matches) > 1 {
			h.postID = matches[1]
			_ = response.Body.Close()
			return true
		}

		if location := response.Header.Get("Location"); location != "" {
			if id := extractPostIDFromText(location); id != "" {
				h.postID = id
				_ = response.Body.Close()
				return true
			}
		}

		bodyBytes, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil {
			continue
		}

		if id := extractPostIDFromText(string(bodyBytes)); id != "" {
			h.postID = id
			return true
		}

		time.Sleep(time.Duration(attempt) * 300 * time.Millisecond)
	}

	return false
}

func extractPostIDFromText(text string) string {
	if text == "" {
		return ""
	}

	if matches := tikTokPostIDRegex.FindStringSubmatch(text); len(matches) > 1 {
		return matches[1]
	}

	if match := ogURLRegex.FindStringSubmatch(text); len(match) > 1 {
		if matches := tikTokPostIDRegex.FindStringSubmatch(match[1]); len(matches) > 1 {
			return matches[1]
		}
	}

	if match := canonicalRegex.FindStringSubmatch(text); len(match) > 1 {
		if matches := tikTokPostIDRegex.FindStringSubmatch(match[1]); len(matches) > 1 {
			return matches[1]
		}
	}

	return ""
}

func extractChallengeFromHTML(body []byte) (challengeB64, cookieName, rciName, rciValue string, ok bool) {
	csMatch := challengeScriptRegex.FindSubmatch(body)
	wciMatch := challengeCookieRegex.FindSubmatch(body)
	if len(csMatch) < 2 || len(wciMatch) < 2 {
		return "", "", "", "", false
	}

	rciNameMatch := rciCookieRegex.FindSubmatch(body)
	rciValueMatch := rciValueRegex.FindSubmatch(body)
	if len(rciNameMatch) > 1 && len(rciValueMatch) > 1 {
		return string(csMatch[1]), string(wciMatch[1]), string(rciNameMatch[1]), string(rciValueMatch[1]), true
	}

	return string(csMatch[1]), string(wciMatch[1]), "", "", true
}

func decodeBase64Lenient(value string) ([]byte, error) {
	if decoded, err := base64.StdEncoding.DecodeString(value); err == nil {
		return decoded, nil
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(value); err == nil {
		return decoded, nil
	}

	padded := value + strings.Repeat("=", (4-len(value)%4)%4)
	return base64.StdEncoding.DecodeString(padded)
}

func solveChallenge(challengeB64 string) (string, error) {
	const maxIndex = 1_000_000

	rawPayload, err := decodeBase64Lenient(challengeB64)
	if err != nil {
		return "", err
	}

	var payload map[string]any
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return "", err
	}

	vRaw, ok := payload["v"].(map[string]any)
	if !ok {
		return "", fmt.Errorf("missing challenge payload")
	}

	expectedDigestB64, _ := vRaw["c"].(string)
	baseHashB64, _ := vRaw["a"].(string)

	expectedDigest, _ := decodeBase64Lenient(expectedDigestB64)
	baseHash, _ := decodeBase64Lenient(baseHashB64)

	if len(expectedDigest) == 0 || len(baseHash) == 0 {
		return "", fmt.Errorf("invalid challenge data")
	}

	prefixLen := len(baseHash)
	buffer := make([]byte, prefixLen, prefixLen+16)
	copy(buffer, baseHash)

	for i := 0; i <= maxIndex; i++ {
		candidate := strconv.AppendInt(buffer[:prefixLen], int64(i), 10)

		sum := sha256.Sum256(candidate)
		if bytes.Equal(sum[:], expectedDigest) {
			payload["d"] = base64.StdEncoding.EncodeToString(candidate[prefixLen:])
			updatedPayload, _ := json.Marshal(payload)
			return base64.StdEncoding.EncodeToString(updatedPayload), nil
		}
	}

	return "", fmt.Errorf("challenge solution not found")
}

func (h *Handler) getTikTokData() TikTokData {
	h.mediaUnavailable = false

	if data, rateLimited := h.fetchTikTokData(""); data != nil {
		return data
	} else if rateLimited {
		slog.Debug("TikTok: API rate-limited, switching to web extraction", "Post", h.postID)
	}
	if h.mediaUnavailable {
		return nil
	}

	if data := h.fetchTikTokDataTikWM(); data != nil {
		return data
	}

	if h.webData == nil {
		slog.Debug("TikTok: Trying web scraping")
		h.scrapeWebData()
	}
	if h.webData != nil {
		return h.webData
	}

	if h.cookies != "" {
		if data, rateLimited := h.fetchTikTokData(h.cookies); data != nil {
			return data
		} else if rateLimited && h.webData == nil {
			slog.Debug("TikTok: API still rate-limited after challenge cookies", "Post", h.postID)
		}
	}
	if h.mediaUnavailable {
		return nil
	}

	return h.webData
}

func (h *Handler) markUnavailableIfRemoved(body []byte) bool {
	var status struct {
		StatusCode int    `json:"status_code"`
		StatusMsg  string `json:"status_msg"`
	}

	if err := json.Unmarshal(body, &status); err != nil {
		return false
	}

	if status.StatusCode == 2053 {
		h.mediaUnavailable = true
		slog.Debug("TikTok: media unavailable", "Post", h.postID, "StatusCode", status.StatusCode, "StatusMsg", status.StatusMsg)
		return true
	}

	return false
}

func (h *Handler) scrapeWebData() {
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar:       jar,
		Transport: refererTransport,
		Timeout:   30 * time.Second,
	}

	webURL := fmt.Sprintf("https://www.tiktok.com/@_/video/%s", h.postID)
	h.webURL = webURL

	fetchWebpage := func() ([]byte, *http.Response, error) {
		req, _ := http.NewRequest("GET", webURL, nil)
		req.Header.Set("User-Agent", WebUserAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		req.Header.Set("Referer", "https://www.tiktok.com/")

		resp, err := client.Do(req)
		if err != nil || resp == nil {
			return nil, nil, err
		}

		bodyBytes, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return nil, resp, readErr
		}

		return bodyBytes, resp, nil
	}

	bodyBytes, resp, err := fetchWebpage()
	if err != nil || resp == nil {
		return
	}

	h.cookies = buildCookieString(jar.Cookies(resp.Request.URL))

	if data := h.extractFromWebData(bodyBytes); data != nil {
		h.webData = data
		return
	}

	for range 2 {
		challengePayload, cookieName, rciName, rciValue, ok := extractChallengeFromHTML(bodyBytes)
		if !ok {
			return
		}

		cookieValue, solveErr := solveChallenge(challengePayload)
		if solveErr != nil {
			slog.Debug("TikTok: Failed to solve challenge", "Error", solveErr.Error())
			return
		}

		cookiesToSet := []*http.Cookie{{
			Name:   cookieName,
			Value:  cookieValue,
			Domain: ".tiktok.com",
			Path:   "/",
			MaxAge: 120,
		}}
		if rciName != "" && rciValue != "" {
			cookiesToSet = append(cookiesToSet, &http.Cookie{
				Name:   rciName,
				Value:  rciValue,
				Domain: ".tiktok.com",
				Path:   "/",
				MaxAge: 120,
			})
		}

		jar.SetCookies(resp.Request.URL, cookiesToSet)

		bodyBytes, resp, err = fetchWebpage()
		if err != nil || resp == nil {
			return
		}

		h.cookies = buildCookieString(jar.Cookies(resp.Request.URL))

		if data := h.extractFromWebData(bodyBytes); data != nil {
			h.webData = data
			return
		}
	}
}

func (h *Handler) extractFromWebData(body []byte) TikTokData {
	match := universalDataRegex.FindSubmatch(body)
	if len(match) < 2 {
		return nil
	}

	var webData WebUniversalData
	if err := json.Unmarshal(match[1], &webData); err != nil {
		return nil
	}

	item := webData.DefaultScope.Webapp.ItemInfo.ItemStruct
	return h.convertWebData(item)
}

func (h *Handler) convertWebData(item WebItemStruct) TikTokData {
	awemeType := 0
	var imagePostInfo ImagePostInfo
	if item.ImagePost != nil {
		awemeType = 2
		images := make([]Image, 0, len(item.ImagePost.Images))
		for _, img := range item.ImagePost.Images {
			if len(img.DisplayImage.URLList) == 0 {
				continue
			}
			images = append(images, Image{
				DisplayImage: Cover{
					URLList: img.DisplayImage.URLList,
				},
			})
		}
		imagePostInfo.Images = images
	}

	playAddr := extractVideoURLs(item.Video)

	cover := extractCoverURLs(item.Video)

	aweme := Aweme{
		AwemeID:       item.ID,
		Desc:          &item.Desc,
		AwemeType:     awemeType,
		ImagePostInfo: imagePostInfo,
		Author: Author{
			Nickname: &item.Author.Nickname,
			UniqueID: item.Author.UniqueID,
		},
		Video: Video{
			PlayAddr:    playAddr,
			Cover:       cover,
			Duration:    item.Video.Duration,
			Width:       item.Video.Width,
			Height:      item.Video.Height,
			BitrateInfo: convertBitrateInfo(item.Video.BitrateInfo),
		},
	}

	return TikTokData(&struct {
		AwemeList []Aweme `json:"aweme_list"`
	}{AwemeList: []Aweme{aweme}})
}

func extractVideoURLs(video WebVideo) PlayAddr {
	urls := []string{}

	for _, br := range video.BitrateInfo {
		for _, url := range br.PlayAddr.URLList {
			if url != "" && !strings.Contains(url, "www.tiktok.com") {
				urls = append(urls, url)
			}
		}
	}

	if video.PlayAddr != "" && !strings.Contains(video.PlayAddr, "www.tiktok.com") {
		urls = append(urls, video.PlayAddr)
	}

	if video.DownloadAddr != "" && !strings.Contains(video.DownloadAddr, "www.tiktok.com") {
		urls = append(urls, video.DownloadAddr)
	}

	return PlayAddr{
		URLList: urls,
		Width:   video.Width,
		Height:  video.Height,
	}
}

func extractCoverURLs(video WebVideo) Cover {
	urls := []string{}

	switch v := video.Cover.(type) {
	case string:
		if v != "" {
			urls = append(urls, v)
		}
	case []any:
		if len(v) > 0 {
			if obj, ok := v[0].(map[string]any); ok {
				if urlList, ok := obj["urlList"].([]any); ok {
					for _, u := range urlList {
						if urlStr, ok := u.(string); ok && urlStr != "" {
							urls = append(urls, urlStr)
						}
					}
				}
			}
		}
	}

	if len(urls) == 0 && video.OriginCover != "" {
		urls = append(urls, video.OriginCover)
	}

	return Cover{URLList: urls}
}

func convertBitrateInfo(webBitrateInfo []WebBitrateInfo) []BitrateInfo {
	result := make([]BitrateInfo, 0, len(webBitrateInfo))

	for _, br := range webBitrateInfo {
		if len(br.PlayAddr.URLList) > 0 {
			result = append(result, BitrateInfo{
				GearName: br.GearName,
				Bitrate:  br.Bitrate,
				PlayAddr: PlayAddr{URLList: br.PlayAddr.URLList},
			})
		}
	}

	return result
}

func buildCookieString(cookies []*http.Cookie) string {
	var parts []string
	for _, c := range cookies {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

func randomUUIDLike() string {
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		generateRandomHex(8),
		generateRandomHex(4),
		generateRandomHex(4),
		generateRandomHex(4),
		generateRandomHex(12),
	)
}

func (h *Handler) getDeviceID() string {
	if h.deviceID == "" {
		h.deviceID = getRandomDeviceID()
	}
	return h.deviceID
}

func (h *Handler) buildAPIQuery() map[string]string {
	now := time.Now()

	return map[string]string{
		"device_platform":       "android",
		"os":                    "android",
		"ssmix":                 "a",
		"_rticket":              strconv.FormatInt(now.UnixMilli(), 10),
		"cdid":                  randomUUIDLike(),
		"channel":               "googleplay",
		"aid":                   "0",
		"app_name":              "musical_ly",
		"version_code":          "350103",
		"version_name":          "35.1.3",
		"manifest_version_code": "2023501030",
		"update_version_code":   "2023501030",
		"ab_version":            "35.1.3",
		"device_type":           "Pixel 7",
		"device_brand":          "Google",
		"resolution":            "1080*2400",
		"dpi":                   "420",
		"language":              "en",
		"app_language":          "en",
		"locale":                "en",
		"os_api":                "29",
		"os_version":            "13",
		"ac":                    "wifi",
		"ac2":                   "wifi5g",
		"uoo":                   "1",
		"is_pad":                "0",
		"app_type":              "normal",
		"current_region":        "US",
		"sys_region":            "US",
		"residence":             "US",
		"carrier_region":        "US",
		"op_region":             "US",
		"region":                "US",
		"timezone_name":         "America/New_York",
		"timezone_offset":       "-14400",
		"last_install_time":     strconv.FormatInt(now.Unix()-int64(rand.Intn(1036801)+86400), 10),
		"build_number":          "35.1.3",
		"host_abi":              "armeabi-v7a",
		"device_id":             h.getDeviceID(),
		"openudid":              generateRandomHex(16),
		"ts":                    strconv.FormatInt(now.Unix(), 10),
		"aweme_id":              h.postID,
	}
}

func isTikTokRateLimited(statusCode int, body []byte) bool {
	if statusCode == http.StatusTooManyRequests {
		return true
	}

	lowerBody := bytes.ToLower(body)
	return bytes.Contains(lowerBody, []byte("ratelimit")) ||
		bytes.Contains(lowerBody, []byte("rate limit")) ||
		bytes.Contains(lowerBody, []byte("temporarily blocked"))
}

func (h *Handler) requestTikTokAPI(endpoint, method string, headers, query map[string]string, body []string) ([]byte, int, error) {
	url := fmt.Sprintf("https://%s/aweme/v1/%s/", APIHostname, endpoint)

	response, err := httpclient.Request(url, httpclient.RequestParams{
		Method:     method,
		Headers:    headers,
		Query:      query,
		BodyString: body,
	})
	if err != nil || response == nil || response.Body == nil {
		return nil, 0, err
	}
	defer response.Body.Close()

	bodyBytes, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, response.StatusCode, err
	}

	return bodyBytes, response.StatusCode, nil
}

func (h *Handler) fetchTikTokDataMultiDetail(headers, query map[string]string) (TikTokData, bool) {
	headersWithArgus := make(map[string]string, len(headers)+2)
	for k, v := range headers {
		headersWithArgus[k] = v
	}
	headersWithArgus["Content-Type"] = "application/x-www-form-urlencoded; charset=UTF-8"
	headersWithArgus["X-Argus"] = ""

	body, statusCode, err := h.requestTikTokAPI(
		"multi/aweme/detail",
		http.MethodPost,
		headersWithArgus,
		query,
		[]string{fmt.Sprintf("aweme_ids=[%s]", h.postID), "request_source=0"},
	)
	if err != nil {
		return nil, false
	}

	if isTikTokRateLimited(statusCode, body) {
		return nil, true
	}
	if h.markUnavailableIfRemoved(body) {
		return nil, false
	}

	var detailResponse struct {
		AwemeDetails []Aweme `json:"aweme_details"`
	}
	if err := json.Unmarshal(body, &detailResponse); err != nil || len(detailResponse.AwemeDetails) == 0 {
		return nil, false
	}

	if detailResponse.AwemeDetails[0].AwemeID != h.postID {
		return nil, false
	}

	return TikTokData(&struct {
		AwemeList []Aweme `json:"aweme_list"`
	}{AwemeList: detailResponse.AwemeDetails[:1]}), false
}

func (h *Handler) fetchTikTokDataFeed(headers, query map[string]string) (TikTokData, bool) {
	body, statusCode, err := h.requestTikTokAPI("feed", http.MethodGet, headers, query, nil)
	if err != nil {
		return nil, false
	}

	if isTikTokRateLimited(statusCode, body) {
		return nil, true
	}
	if h.markUnavailableIfRemoved(body) {
		return nil, false
	}

	var tikTokData TikTokData
	if err := json.Unmarshal(body, &tikTokData); err != nil {
		return nil, false
	}

	if len(tikTokData.AwemeList) == 0 || tikTokData.AwemeList[0].AwemeID != h.postID {
		return nil, false
	}

	return tikTokData, false
}

func (h *Handler) fetchTikTokData(extraCookies string) (TikTokData, bool) {
	cookie := fmt.Sprintf("odin_tt=%s", generateRandomHex(160))
	if extraCookies != "" {
		cookie += "; " + extraCookies
	}

	headers := map[string]string{
		"User-Agent": AppUserAgent,
		"Accept":     "application/json",
		"Referer":    "https://www.tiktok.com/",
		"Origin":     "https://www.tiktok.com",
		"Cookie":     cookie,
	}

	queryParams := h.buildAPIQuery()

	data, multiRateLimited := h.fetchTikTokDataMultiDetail(headers, queryParams)
	if data != nil {
		return data, false
	}

	data, feedRateLimited := h.fetchTikTokDataFeed(headers, queryParams)
	if data != nil {
		return data, false
	}

	return nil, multiRateLimited || feedRateLimited
}

func getCaption(tikTokData TikTokData) string {
	if len(tikTokData.AwemeList) == 0 {
		return ""
	}
	aweme := tikTokData.AwemeList[0]
	if aweme.Author.Nickname != nil && aweme.Desc != nil {
		return fmt.Sprintf("<b>%s</b>:\n%s",
			html.EscapeString(*aweme.Author.Nickname),
			html.EscapeString(*aweme.Desc))
	}
	return ""
}

func (h *Handler) handleImages(tikTokData TikTokData) ([]gotgbot.InputMedia, func(), bool) {
	images := tikTokData.AwemeList[0].ImagePostInfo.Images
	mediaItems := make([]gotgbot.InputMedia, len(images))

	results := downloader.DownloadAllMedia(images, func(index int, media Image) (gotgbot.InputMedia, func(), error) {
		imageURL := pickImageURL(media)
		if imageURL == "" {
			return nil, nil, fmt.Errorf("no image url found")
		}

		file, cleanup, err := downloader.FetchStreamFromURL(imageURL)
		if err != nil {
			return nil, cleanup, err
		}

		return &gotgbot.InputMediaPhoto{
			Media: downloader.InputFileFromReader(utils.SanitizeString(
				fmt.Sprintf("SmudgeLord-TikTok_%d_%s_%s", index, h.username, h.postID)),
				file),
		}, cleanup, nil
	})

	var cleanups []func()
	var incomplete bool

	for _, result := range results {
		if result.Err != nil {
			incomplete = true
			slog.Error("Failed to download media", "Post", []string{h.username, h.postID}, "Index", result.Index)
			continue
		}
		if result.Media != nil {
			mediaItems[result.Index] = result.Media
			if result.Cleanup != nil {
				cleanups = append(cleanups, result.Cleanup)
			}
		}
	}

	nonNil := make([]gotgbot.InputMedia, 0, len(mediaItems))
	for _, m := range mediaItems {
		if m != nil {
			nonNil = append(nonNil, m)
		}
	}

	return nonNil, downloader.CombineCleanups(cleanups...), incomplete
}

func (h *Handler) handleVideo(tikTokData TikTokData) ([]gotgbot.InputMedia, func()) {
	if len(tikTokData.AwemeList) == 0 {
		return nil, nil
	}

	video := tikTokData.AwemeList[0].Video
	videoURLs := video.PlayAddr.URLList

	for _, br := range video.BitrateInfo {
		videoURLs = append(videoURLs, br.PlayAddr.URLList...)
	}

	var validURLs []string
	for _, url := range videoURLs {
		if url != "" && !strings.Contains(url, "www.tiktok.com") {
			validURLs = append(validURLs, url)
		}
	}

	if len(validURLs) == 0 {
		return nil, nil
	}

	referer := h.webURL
	if referer == "" {
		referer = fmt.Sprintf("https://www.tiktok.com/@_/video/%s", h.postID)
	}

	var file io.ReadCloser
	var fileCleanup func()
	var err error
	for _, videoURL := range validURLs {
		file, fileCleanup, err = h.fetchStreamWithReferer(videoURL, referer)
		if err == nil {
			break
		}
	}

	if err != nil {
		slog.Error("TikTok: All video URLs failed", "Post", h.postID)
		return nil, nil
	}

	var thumbnail []byte
	if len(video.Cover.URLList) > 0 {
		thumbnail, err = h.fetchWithReferer(video.Cover.URLList[0], referer)
		if err != nil {
			if fileCleanup != nil {
				fileCleanup()
			}
			slog.Error("TikTok: Failed to fetch thumbnail", "Post", h.postID)
			return nil, nil
		}
		if len(thumbnail) > 0 {
			thumbnail, _ = images.ResizeThumbnail(thumbnail)
		}
	}

	media := &gotgbot.InputMediaVideo{
		Media:             downloader.InputFileFromReader(utils.SanitizeString(fmt.Sprintf("SmudgeLord-TikTok_%s_%s", h.username, h.postID)), file),
		Width:             int64(video.PlayAddr.Width),
		Height:            int64(video.PlayAddr.Height),
		Duration:          int64(video.Duration),
		SupportsStreaming: true,
	}
	if len(thumbnail) > 0 {
		media.Thumbnail = downloader.InputFileFromBytes(utils.SanitizeString(fmt.Sprintf("SmudgeLord-TikTok_%s_%s", h.username, h.postID)), thumbnail)
	}

	return []gotgbot.InputMedia{media}, downloader.CombineCleanups(fileCleanup)
}

func pickImageURL(media Image) string {
	for _, url := range media.DisplayImage.URLList {
		if url != "" {
			return url
		}
	}

	for _, url := range media.Thumbnail.URLList {
		if url != "" {
			return url
		}
	}

	return ""
}

func (h *Handler) fetchWithReferer(url, referer string) ([]byte, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", WebUserAgent)
	req.Header.Set("Accept", "video/webm,video/*;q=0.9,*/*;q=0.5")
	req.Header.Set("Referer", referer)
	req.Header.Set("Origin", "https://www.tiktok.com")

	if h.cookies != "" {
		req.Header.Set("Cookie", h.cookies)
	}

	client := &http.Client{
		Transport: refererTransport,
		Timeout:   30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 && h.cookies != "" {
				req.Header.Set("Cookie", h.cookies)
			}
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	return io.ReadAll(resp.Body)
}

func (h *Handler) fetchStreamWithReferer(url, referer string) (io.ReadCloser, func(), error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, nil, err
	}

	req.Header.Set("User-Agent", WebUserAgent)
	req.Header.Set("Accept", "video/webm,video/*;q=0.9,*/*;q=0.5")
	req.Header.Set("Referer", referer)
	req.Header.Set("Origin", "https://www.tiktok.com")

	if h.cookies != "" {
		req.Header.Set("Cookie", h.cookies)
	}

	client := &http.Client{
		Transport: refererTransport,
		Timeout:   30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 && h.cookies != "" {
				req.Header.Set("Cookie", h.cookies)
			}
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	if resp == nil || resp.Body == nil {
		return nil, nil, fmt.Errorf("empty response body")
	}

	cleanup := func() {
		_ = resp.Body.Close()
	}

	if resp.StatusCode != http.StatusOK {
		cleanup()
		return nil, nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(contentType, "application/vnd.apple.mpegurl") || strings.HasSuffix(strings.ToLower(url), ".m3u8") {
		bodyBytes, readErr := io.ReadAll(resp.Body)
		cleanup()
		if readErr != nil {
			return nil, nil, readErr
		}

		tmpFile, err := downloader.DownloadM3U8(bytes.NewReader(bodyBytes), resp.Request.URL, nil, nil)
		if err != nil {
			return nil, nil, err
		}

		cleanupTmp := func() {
			_ = tmpFile.Close()
			_ = os.Remove(tmpFile.Name())
		}
		return tmpFile, cleanupTmp, nil
	}

	return downloader.SpoolToTempFile(resp.Body)
}
