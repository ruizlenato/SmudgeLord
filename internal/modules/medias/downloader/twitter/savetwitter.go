package twitter

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
)

var (
	saveID     = regexp.MustCompile(`id="TwitterId"\s+value="([0-9]+)"`)
	saveTitle  = regexp.MustCompile(`<h3>([^<]*)</h3>`)
	saveItem   = regexp.MustCompile(`<img\s+src="(https://pbs\.twimg\.com/media/[\w-]+\.(?:jpg|jpeg|png|webp))(?:\?[^"<>]*)?"|<div class="tw-video">`)
	saveMP4    = regexp.MustCompile(`href="(https://dl\.snapcdn\.app/get\?token=[A-Za-z0-9._~-]+)"[^>]*>[^<]*<i[^>]*></i>\s*Download MP4 \(([0-9]{2,4})p\)`)
	saveDirect = regexp.MustCompile(`data-audioUrl="(https://video\.twimg\.com/[\w/-]+\.mp4(?:\?tag=\d+)?)"`)
)

func (h *Handler) getSaveTwitterData() *FxTwitterAPIData {
	headers := downloader.CloneHeaders(embedAPIHeaders)
	headers["Content-Type"] = "application/x-www-form-urlencoded"
	response, err := httpclient.Request("https://savetwitter.net/api/ajaxSearch", httpclient.RequestParams{
		Method:     http.MethodPost,
		Headers:    headers,
		Redirects:  1,
		BodyString: []string{"q=" + url.QueryEscape("https://x.com/i/status/"+h.postID), "lang=en"},
	})
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	var result struct {
		Status string `json:"status"`
		Data   string `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&result) != nil || result.Status != "ok" {
		return nil
	}
	return h.parseSaveTwitter(result.Data)
}

func (h *Handler) parseSaveTwitter(body string) *FxTwitterAPIData {
	if id := saveID.FindStringSubmatch(body); len(id) != 2 || id[1] != h.postID {
		return nil
	}
	matches := saveItem.FindAllStringSubmatchIndex(body, 5)
	if len(matches) == 0 || len(matches) > 4 {
		return nil
	}
	tweet := FxTwitterTweet{ID: h.postID, Media: &FxTwitterMediaList{}}
	if title := saveTitle.FindStringSubmatch(body); len(title) == 2 {
		tweet.Text = trimTrailingTCo(html.UnescapeString(title[1]))
	}
	for i, m := range matches {
		if m[2] >= 0 {
			tweet.Media.All = append(tweet.Media.All, FxTwitterMedia{Type: "photo", URL: body[m[2]:m[3]] + "?name=orig"})
			continue
		}
		end := len(body)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		block := body[m[1]:end]
		var variants []videoVariantRef
		for _, link := range saveMP4.FindAllStringSubmatch(block, 10) {
			height, _ := strconv.Atoi(link[2])
			variants = append(variants, videoVariantRef{url: link[1], bitrate: height})
		}
		if direct := saveDirect.FindStringSubmatch(block); len(direct) == 2 {
			variants = append(variants, videoVariantRef{url: direct[1]})
		}
		if len(variants) == 0 {
			return nil
		}
		tweet.Media.All = append(tweet.Media.All, FxTwitterMedia{Type: "video", saveVariants: variants})
	}
	return &FxTwitterAPIData{Code: http.StatusOK, Tweet: tweet}
}

func probeSaveVideo(raw string) (int64, error) {
	response, err := httpclient.Request(raw, httpclient.RequestParams{
		Method:    http.MethodGet,
		Redirects: 1,
		Headers:   map[string]string{"Range": "bytes=0-0", "User-Agent": embedAPIHeaders["User-Agent"]},
	})
	if err != nil {
		return 0, errors.New("video probe failed")
	}
	defer response.Body.Close()
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "video/mp4") {
		return 0, errors.New("not an MP4 video")
	}
	if response.StatusCode == http.StatusOK {
		return response.ContentLength, nil
	}
	total, ok := strings.CutPrefix(response.Header.Get("Content-Range"), "bytes 0-0/")
	if response.StatusCode != http.StatusPartialContent || !ok {
		return 0, errors.New("invalid video range")
	}
	return strconv.ParseInt(total, 10, 64)
}

func (h *Handler) downloadSaveVideo(variants []videoVariantRef, filename string) (gotgbot.InputMedia, func(), error) {
	raw, err := selectVideoVariant(variants, h.forceSmallVideos, h.forceBigVideos, probeSaveVideo)
	if err != nil {
		return nil, nil, err
	}
	ctx := lifecycle.ShutdownContext()
	response, err := httpclient.DefaultHTTPCaller.CallContext(ctx, raw, httpclient.RequestParams{
		Method:    http.MethodGet,
		Redirects: 1,
		Headers:   map[string]string{"User-Agent": embedAPIHeaders["User-Agent"]},
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, errors.New("SaveTwitter video request failed")
	}
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "video/mp4") {
		response.Body.Close()
		return nil, nil, fmt.Errorf("invalid SaveTwitter video response (%d)", response.StatusCode)
	}
	if !h.forceBigVideos && response.ContentLength > maxVideoSize {
		response.Body.Close()
		return nil, nil, downloader.NewFileTooLargeError(response.ContentLength, maxVideoSize)
	}
	file, cleanup, err := downloader.SpoolMediaStream(ctx, response.Body, response.ContentLength)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if info.Size() == 0 {
		cleanup()
		return nil, nil, errors.New("empty SaveTwitter video")
	}
	if !h.forceBigVideos && info.Size() > maxVideoSize {
		cleanup()
		return nil, nil, downloader.NewFileTooLargeError(info.Size(), maxVideoSize)
	}
	return &gotgbot.InputMediaVideo{Media: downloader.InputFileFromReader(filename, file), ShowCaptionAboveMedia: true, SupportsStreaming: true}, cleanup, nil
}
