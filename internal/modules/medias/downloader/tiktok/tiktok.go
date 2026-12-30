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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/httpclient"

	"github.com/ruizlenato/smudgelord/internal/lifecycle"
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
	refererTransport = newRefererTransport()
)

func newRefererTransport() *http.Transport {
	transport := httpclient.NewTransport()
	transport.MaxConnsPerHost = 10
	return transport
}

func appendUniqueURLs(dst []string, candidates ...string) []string {
	for _, candidate := range candidates {
		if candidate != "" && !slices.Contains(dst, candidate) {
			dst = append(dst, candidate)
		}
	}
	return dst
}

func (h *Handler) fetchTikTokDataTikWM() TikTokData {
	form := url.Values{}
	form.Set("url", fmt.Sprintf("https://www.tiktok.com/@_/video/%s", h.postID))
	form.Set("hd", "1")

	req, err := http.NewRequestWithContext(lifecycle.ShutdownContext(), http.MethodPost, tikwmAPIURL, strings.NewReader(form.Encode()))
	if err != nil {
		slog.Debug("TikTok: TikWM request build failed", "Post", h.postID, "Error", err)
		return nil
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := tikwmHTTPClient.Do(req)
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

	if tikwmResp.Data.HDPlay == "" && tikwmResp.Data.Play == "" && tikwmResp.Data.WmPlay == "" {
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
						URLList: appendUniqueURLs(nil, data.HDPlay, data.Play, data.WmPlay),
					},
					Cover: Cover{
						URLList: appendUniqueURLs(nil, data.Cover, data.OriginCover),
					},
					Duration: data.Duration,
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

	key := downloader.NewMediaCacheKey(downloader.CacheTikTok, handler.postID)
	if postInfo, found, err := downloader.GetMediaCache(key); err == nil && found {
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
		var downloadErr error

		isImages := slices.Contains([]int{2, 68, 150}, tikTokData.AwemeList[0].AwemeType)
		if isImages {
			collection := handler.handleImages(tikTokData)
			postInfo.Medias, cleanup, downloadErr = collection.Medias, collection.Cleanup, collection.FailureError()
		} else {
			postInfo.Medias, cleanup, downloadErr = handler.handleVideo(tikTokData)
			if len(postInfo.Medias) == 0 && downloadErr != nil && handler.webData == nil {
				slog.Info("TikTok: Video URLs failed, trying web scrape fallback", "Post", handler.postID, "Error", downloadErr.Error())
				if cleanup != nil {
					cleanup()
					cleanup = nil
				}
				handler.scrapeWebData()
				if handler.webData != nil && len(handler.webData.AwemeList) > 0 {
					postInfo.Medias, cleanup, downloadErr = handler.handleVideo(handler.webData)
				} else if handler.unavailableReason != "" {
					return handler.unavailablePostInfo()
				}
			}
			if len(postInfo.Medias) == 0 && downloadErr != nil {
				slog.Error("TikTok: All video URLs failed", "Post", handler.postID, "Error", downloadErr.Error())
			}
		}
		if len(postInfo.Medias) == 0 && downloadErr != nil {
			post := downloader.NewErrorPostInfo(handler.postID, downloadErr)
			post.Cleanup = cleanup
			return post
		}
		postInfo.Cleanup = downloader.CombineCleanups(cleanup)
		postInfo.Err = downloadErr
		return key.Bind(downloader.NewMediaPostInfo(postInfo, downloadErr != nil))
	}

	if handler.mediaUnavailable {
		return handler.unavailablePostInfo()
	}

	slog.Debug("TikTok: All extraction methods failed")
	return downloader.NewErrorPostInfo(handler.postID, handler.apiError)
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

		if attempt < maxResolveAttempts && lifecycle.Wait(lifecycle.ShutdownContext(), time.Duration(attempt)*300*time.Millisecond) != nil {
			return false
		}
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
	h.unavailableReason = ""
	h.apiError = nil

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
	if h.webData != nil || h.mediaUnavailable {
		return h.webData
	}

	if h.cookies != "" {
		if data, rateLimited := h.fetchTikTokData(h.cookies); data != nil {
			return data
		} else if rateLimited && h.webData == nil {
			slog.Debug("TikTok: API still rate-limited after challenge cookies", "Post", h.postID)
		}
	}
	return nil
}

func (h *Handler) unavailablePostInfo() downloader.PostInfo {
	if h.unavailableReason == "private" {
		return downloader.NewErrorPostInfo(h.postID, downloader.ErrPrivateMedia)
	}
	return downloader.NewUnavailablePostInfoWithReason(h.postID, h.unavailableReason)
}

func (h *Handler) markUnavailableFromAPI(body []byte) bool {
	var status struct {
		StatusCode int    `json:"status_code"`
		StatusMsg  string `json:"status_msg"`
	}

	if err := json.Unmarshal(body, &status); err != nil {
		return false
	}

	return h.markUnavailable(status.StatusCode, status.StatusMsg, status.StatusCode == 2053)
}

func (h *Handler) markUnavailable(code int, message string, removed bool) bool {
	if code == 0 {
		return false
	}

	msg := strings.ToLower(strings.TrimSpace(message))
	msg = strings.TrimSuffix(msg, ".")
	switch {
	case msg == "private video", msg == "private account", msg == "private post",
		msg == "this video is private", strings.HasPrefix(msg, "this video is private."),
		msg == "this account is private", strings.HasPrefix(msg, "this account is private."),
		msg == "this post is private", strings.HasPrefix(msg, "this post is private."):
		h.unavailableReason = "private"
	case strings.Contains(msg, "age-restricted"), strings.Contains(msg, "age restricted"), strings.Contains(msg, "age restriction"):
		h.unavailableReason = "age-restricted"
	case !removed:
		return false
	}

	h.mediaUnavailable = true
	slog.Debug("TikTok: media unavailable", "Post", h.postID, "StatusCode", code, "StatusMsg", message)
	return true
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

	fetchWebpage := func() ([]byte, *url.URL, int, error) {
		req, err := http.NewRequestWithContext(lifecycle.ShutdownContext(), http.MethodGet, webURL, nil)
		if err != nil {
			return nil, nil, 0, err
		}
		req.Header.Set("User-Agent", WebUserAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		req.Header.Set("Referer", "https://www.tiktok.com/")

		resp, err := client.Do(req)
		if err != nil || resp == nil {
			return nil, nil, 0, err
		}

		bodyBytes, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		var requestURL *url.URL
		if resp.Request != nil {
			requestURL = resp.Request.URL
		}
		if readErr != nil {
			return nil, requestURL, resp.StatusCode, readErr
		}

		return bodyBytes, requestURL, resp.StatusCode, nil
	}

	bodyBytes, requestURL, statusCode, err := fetchWebpage()
	if err != nil || requestURL == nil {
		return
	}

	h.cookies = buildCookieString(jar.Cookies(requestURL))

	if data := h.extractFromWebData(bodyBytes, statusCode); data != nil || h.mediaUnavailable {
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

		jar.SetCookies(requestURL, cookiesToSet)

		bodyBytes, requestURL, statusCode, err = fetchWebpage()
		if err != nil || requestURL == nil {
			return
		}

		h.cookies = buildCookieString(jar.Cookies(requestURL))

		if data := h.extractFromWebData(bodyBytes, statusCode); data != nil || h.mediaUnavailable {
			h.webData = data
			return
		}
	}
}

func (h *Handler) extractFromWebData(body []byte, statusCode int) TikTokData {
	match := universalDataRegex.FindSubmatch(body)
	if len(match) < 2 {
		return nil
	}

	var webData WebUniversalData
	if err := json.Unmarshal(match[1], &webData); err != nil {
		return nil
	}

	webApp := webData.DefaultScope.Webapp
	if statusCode >= 200 && statusCode < 300 && h.markUnavailable(webApp.StatusCode, webApp.StatusMsg, false) {
		return nil
	}
	item := webApp.ItemInfo.ItemStruct
	if item.ID == "" || item.ID != h.postID {
		return nil
	}
	data := h.convertWebData(item)
	aweme := data.AwemeList[0]
	if len(aweme.Video.PlayAddr.URLList) == 0 && len(aweme.ImagePostInfo.Images) == 0 {
		return nil
	}
	return data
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
	if err != nil {
		h.apiError = err
		return nil, 0, err
	}
	if response == nil || response.Body == nil {
		h.apiError = fmt.Errorf("missing TikTok response body")
		return nil, 0, h.apiError
	}
	defer response.Body.Close()

	bodyBytes, err := io.ReadAll(response.Body)
	if err != nil {
		h.apiError = err
		return nil, response.StatusCode, err
	}
	if isTikTokRateLimited(response.StatusCode, bodyBytes) {
		h.apiError = &downloader.HTTPStatusError{Code: http.StatusTooManyRequests, URL: url}
	} else if response.StatusCode < 200 || response.StatusCode >= 300 {
		h.apiError = &downloader.HTTPStatusError{Code: response.StatusCode, URL: url}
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
	if statusCode < 200 || statusCode >= 300 || h.markUnavailableFromAPI(body) {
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
	if statusCode < 200 || statusCode >= 300 || h.markUnavailableFromAPI(body) {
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
	if h.unavailableReason != "" {
		return nil, false
	}

	data, feedRateLimited := h.fetchTikTokDataFeed(headers, queryParams)
	if data != nil {
		h.mediaUnavailable = false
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

func (h *Handler) handleImages(tikTokData TikTokData) downloader.MediaCollection {
	images := tikTokData.AwemeList[0].ImagePostInfo.Images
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

	collection := downloader.CollectMediaResults(results, downloader.AllowPartial)
	for _, result := range collection.Failures {
		slog.Error("Failed to download media", "Post", []string{h.username, h.postID}, "Index", result.Index)
	}
	return collection
}

func (h *Handler) handleVideo(tikTokData TikTokData) ([]gotgbot.InputMedia, func(), error) {
	if len(tikTokData.AwemeList) == 0 {
		return nil, nil, downloader.ErrUnsupportedMedia
	}

	video := tikTokData.AwemeList[0].Video
	videoURLs := appendUniqueURLs(nil, video.PlayAddr.URLList...)

	for _, br := range video.BitrateInfo {
		videoURLs = appendUniqueURLs(videoURLs, br.PlayAddr.URLList...)
	}

	var validURLs []string
	for _, url := range videoURLs {
		if !strings.Contains(url, "www.tiktok.com") {
			validURLs = append(validURLs, url)
		}
	}

	if len(validURLs) == 0 {
		return nil, nil, downloader.ErrUnsupportedMedia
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
		return nil, fileCleanup, err
	}

	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-TikTok_%s_%s", h.username, h.postID))
	var thumbnail gotgbot.InputFile
	if len(video.Cover.URLList) > 0 && video.Cover.URLList[0] != "" {
		var thumbErr error
		thumbnail, thumbErr = h.downloadThumbnail(video.Cover.URLList[0], referer, filename)
		if thumbErr != nil {
			slog.Info("TikTok: Failed to prepare thumbnail", "Post", h.postID, "Error", thumbErr.Error())
		}
	}

	media := &gotgbot.InputMediaVideo{
		Media:             downloader.InputFileFromReader(filename, file),
		Thumbnail:         thumbnail,
		Width:             int64(video.PlayAddr.Width),
		Height:            int64(video.PlayAddr.Height),
		Duration:          int64(video.Duration),
		SupportsStreaming: true,
	}

	return []gotgbot.InputMedia{media}, downloader.CombineCleanups(fileCleanup), nil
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

func (h *Handler) downloadThumbnail(thumbnailURL, referer, filename string) (gotgbot.InputFile, error) {
	headers := map[string]string{
		"User-Agent": WebUserAgent,
		"Accept":     "video/webm,video/*;q=0.9,*/*;q=0.5",
		"Referer":    referer,
		"Origin":     "https://www.tiktok.com",
	}
	if h.cookies != "" {
		headers["Cookie"] = h.cookies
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

	return downloader.FetchThumbnail(lifecycle.ShutdownContext(), thumbnailURL, downloader.ThumbnailOptions{
		Filename: filename,
		Headers:  headers,
		Client:   client,
	})
}

func (h *Handler) fetchStreamWithReferer(url, referer string) (io.ReadCloser, func(), error) {
	ctx := lifecycle.ShutdownContext()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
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
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	file, cleanup, err := downloader.SpoolMediaResponse(ctx, url, resp)
	if err != nil {
		return nil, nil, err
	}
	return file, cleanup, nil
}
