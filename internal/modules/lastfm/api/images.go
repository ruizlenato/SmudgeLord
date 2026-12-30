package lastfmapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/ruizlenato/smudgelord/internal/database/cache"
	"github.com/ruizlenato/smudgelord/internal/httpclient"
)

func bestImageURL(images []image) string {
	for i := len(images) - 1; i >= 0; i-- {
		if strings.TrimSpace(images[i].Text) != "" {
			return images[i].Text
		}
	}
	return ""
}

func (lfm *LastFM) GetArtistImage(artistName string) string {
	if strings.TrimSpace(artistName) == "" {
		return ""
	}

	response, err := httpclient.Request(lastFMAPI, httpclient.RequestParams{
		Method: "GET",
		Query: map[string]string{
			"method":  "artist.getinfo",
			"artist":  artistName,
			"api_key": lfm.resolvedAPIKey(),
			"format":  "json",
		},
	})
	if err != nil {
		return ""
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return ""
	}

	var payload struct {
		Artist *struct {
			Image []image `json:"image"`
		} `json:"artist"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return ""
	}
	if payload.Artist == nil {
		return ""
	}

	return bestImageURL(payload.Artist.Image)
}

func (lfm *LastFM) GetAlbumImage(artistName, albumName, albumMBID string) string {
	artistName = strings.TrimSpace(artistName)
	albumName = strings.TrimSpace(albumName)
	albumMBID = strings.TrimSpace(albumMBID)
	if albumMBID == "" && (artistName == "" || albumName == "") {
		return ""
	}

	query := map[string]string{
		"method":  "album.getinfo",
		"api_key": lfm.resolvedAPIKey(),
		"format":  "json",
	}
	if albumMBID != "" {
		query["mbid"] = albumMBID
	} else {
		query["artist"] = artistName
		query["album"] = albumName
	}

	response, err := httpclient.Request(lastFMAPI, httpclient.RequestParams{
		Method: "GET",
		Query:  query,
	})
	if err != nil {
		return ""
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return ""
	}

	var payload struct {
		Album *struct {
			Image []image `json:"image"`
		} `json:"album"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return ""
	}
	if payload.Album == nil {
		return ""
	}

	return bestImageURL(payload.Album.Image)
}

func (lfm *LastFM) ResolveArtistImage(artistName, initial string) string {
	key := normalizeArtistName(artistName)
	if key == "" {
		return ""
	}

	cached := lfm.getArtistImageCache(key)
	if isUsableArtistImageURL(cached) {
		return cached
	}
	if cached == "__none__" {
		return ""
	}

	imageURL := initial
	if !isUsableArtistImageURL(imageURL) {
		imageURL = lfm.GetArtistImage(artistName)
	}
	if !isUsableArtistImageURL(imageURL) {
		imageURL = lfm.GetDeezerArtistImage(artistName)
	}

	if isUsableArtistImageURL(imageURL) {
		lfm.setArtistImageCache(key, imageURL, 24*time.Hour)
	} else {
		lfm.setArtistImageCache(key, "__none__", 30*time.Minute)
	}

	return imageURL
}

func (lfm *LastFM) ResolveAlbumImage(artistName, albumName, albumMBID, initial string) string {
	key := normalizeAlbumKey(artistName, albumName, albumMBID)
	if key == "" {
		return ""
	}

	cached := lfm.getAlbumImageCache(key)
	if isUsableArtistImageURL(cached) {
		return cached
	}
	if cached == "__none__" {
		return ""
	}

	imageURL := initial
	if !isUsableArtistImageURL(imageURL) {
		imageURL = lfm.GetAlbumImage(artistName, albumName, albumMBID)
	}

	if isUsableArtistImageURL(imageURL) {
		lfm.setAlbumImageCache(key, imageURL, 24*time.Hour)
	} else {
		lfm.setAlbumImageCache(key, "__none__", 30*time.Minute)
	}

	return imageURL
}

func (lfm *LastFM) GetDeezerArtistImage(artistName string) string {
	artistName = strings.TrimSpace(artistName)
	if artistName == "" {
		return ""
	}

	response, err := httpclient.Request("https://api.deezer.com/search/artist", httpclient.RequestParams{
		Method: "GET",
		Query: map[string]string{
			"q":      artistName,
			"limit":  "5",
			"strict": "on",
		},
	})
	if err != nil {
		return ""
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return ""
	}

	var payload struct {
		Data []struct {
			Name          string `json:"name"`
			PictureXL     string `json:"picture_xl"`
			PictureBig    string `json:"picture_big"`
			PictureMedium string `json:"picture_medium"`
			PictureSmall  string `json:"picture_small"`
			Picture       string `json:"picture"`
		} `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return ""
	}

	for _, node := range payload.Data {
		if !sameArtistName(artistName, node.Name) {
			continue
		}
		for _, candidate := range []string{node.PictureXL, node.PictureBig, node.PictureMedium, node.PictureSmall, node.Picture} {
			if strings.TrimSpace(candidate) != "" {
				return candidate
			}
		}
	}

	return ""
}

func sameArtistName(expected, actual string) bool {
	e := normalizeArtistName(expected)
	a := normalizeArtistName(actual)
	return e != "" && e == a
}

func normalizeArtistName(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	decomposed := norm.NFKD.String(s)
	b := make([]rune, 0, len(decomposed))
	for _, r := range decomposed {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSpace(r) {
			b = append(b, r)
		}
	}
	clean := strings.Join(strings.Fields(string(b)), " ")
	return artistNameSanitizer.ReplaceAllString(clean, " ")
}

func normalizeAlbumKey(artistName, albumName, albumMBID string) string {
	mbid := strings.TrimSpace(strings.ToLower(albumMBID))
	if mbid != "" {
		return "mbid:" + mbid
	}

	artist := normalizeArtistName(artistName)
	album := normalizeArtistName(albumName)
	if artist == "" || album == "" {
		return ""
	}
	return artist + "|" + album
}

var artistNameSanitizer = regexp.MustCompile(`\s+`)

func isUsableArtistImageURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	p := strings.ToLower(parsed.Path)
	if strings.Contains(p, "2a96cbd8b46e442fc41c2b86b821562f") {
		return false
	}
	if strings.Contains(p, "4128a6eb29f94943c9d206c08e625904") {
		return false
	}
	return true
}

func (lfm *LastFM) getArtistImageCache(key string) string {
	val, found, err := cache.Lookup("lastfm:artist_image:" + key)
	if err != nil || !found {
		return ""
	}
	return strings.TrimSpace(val)
}

func (lfm *LastFM) setArtistImageCache(key, url string, ttl time.Duration) {
	if ttl <= 0 {
		ttl = time.Hour
	}
	_ = cache.SetCache("lastfm:artist_image:"+key, url, ttl)
}

func (lfm *LastFM) getAlbumImageCache(key string) string {
	val, found, err := cache.Lookup("lastfm:album_image:" + key)
	if err != nil || !found {
		return ""
	}
	return strings.TrimSpace(val)
}

func (lfm *LastFM) setAlbumImageCache(key, url string, ttl time.Duration) {
	if ttl <= 0 {
		ttl = time.Hour
	}
	_ = cache.SetCache("lastfm:album_image:"+key, url, ttl)
}
