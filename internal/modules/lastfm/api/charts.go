package lastfmapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
)

func (lfm *LastFM) GetTopAlbums(username, period string, limit int) ([]topAlbum, error) {
	if limit <= 0 {
		limit = 9
	}
	if limit > 500 {
		limit = 500
	}

	body, err := lfm.getTop(methodTopAlbums, username, period, limit)
	if err != nil {
		return nil, err
	}

	var response topAlbumsResponse
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&response); err != nil {
		return nil, fmt.Errorf("error decoding top albums: %w", err)
	}
	if response.TopAlbums == nil {
		return nil, errors.New("no top albums")
	}

	return response.TopAlbums.Albums, nil
}

func (lfm *LastFM) GetTopArtists(username, period string, limit int) ([]topArtist, error) {
	if limit <= 0 {
		limit = 9
	}
	if limit > 500 {
		limit = 500
	}

	body, err := lfm.getTop(methodTopArtists, username, period, limit)
	if err != nil {
		return nil, err
	}

	var response topArtistsResponse
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&response); err != nil {
		return nil, fmt.Errorf("error decoding top artists: %w", err)
	}
	if response.TopArtists == nil {
		return nil, errors.New("no top artists")
	}

	return response.TopArtists.Artists, nil
}

func (lfm *LastFM) GetTopTracks(username, period string, limit int) ([]topTrack, error) {
	if limit <= 0 {
		limit = 9
	}
	if limit > 500 {
		limit = 500
	}

	body, err := lfm.getTop(methodTopTracks, username, period, limit)
	if err != nil {
		return nil, err
	}

	var response topTracksResponse
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&response); err != nil {
		return nil, fmt.Errorf("error decoding top tracks: %w", err)
	}
	if response.TopTracks == nil {
		return nil, errors.New("no top tracks")
	}

	return response.TopTracks.Tracks, nil
}

func (lfm *LastFM) GetTopCollageItems(collageType, username, period string, limit int) ([]TopCollageItem, error) {
	if from, to, ok := parseCustomPeriodRange(period); ok {
		switch collageType {
		case "album":
			albums, err := lfm.GetWeeklyAlbums(username, from, to)
			if err != nil {
				return nil, err
			}
			if limit > 0 && len(albums) > limit {
				albums = albums[:limit]
			}
			type albumResult struct {
				idx  int
				item TopCollageItem
			}
			items := make([]TopCollageItem, len(albums))
			results := make(chan albumResult, len(albums))
			sem := make(chan struct{}, 8)
			var wg sync.WaitGroup

			for i, a := range albums {
				wg.Add(1)
				go func(idx int, album weeklyAlbum) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()

					plays, _ := strconv.Atoi(album.Playcount)
					artistName := strings.TrimSpace(album.Artist.Text)
					if artistName == "" {
						artistName = strings.TrimSpace(album.Artist.Name)
					}
					imageURL := lfm.ResolveAlbumImage(artistName, album.Name, album.MBID, bestImageURL(album.Image))
					results <- albumResult{idx: idx, item: TopCollageItem{
						Title:     album.Name,
						Subtitle:  artistName,
						Playcount: plays,
						ImageURL:  imageURL,
					}}
				}(i, a)
			}

			go func() {
				wg.Wait()
				close(results)
			}()

			for res := range results {
				items[res.idx] = res.item
			}
			return items, nil
		case "artist":
			artists, err := lfm.GetWeeklyArtists(username, from, to)
			if err != nil {
				return nil, err
			}
			if limit > 0 && len(artists) > limit {
				artists = artists[:limit]
			}
			type artistResult struct {
				idx  int
				item TopCollageItem
			}
			items := make([]TopCollageItem, len(artists))
			results := make(chan artistResult, len(artists))
			sem := make(chan struct{}, 8)
			var wg sync.WaitGroup

			for i, a := range artists {
				wg.Add(1)
				go func(idx int, artist weeklyArtist) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()

					plays, _ := strconv.Atoi(artist.Playcount)
					imageURL := lfm.ResolveArtistImage(artist.Name, bestImageURL(artist.Image))
					results <- artistResult{idx: idx, item: TopCollageItem{
						Title:     artist.Name,
						Playcount: plays,
						ImageURL:  imageURL,
					}}
				}(i, a)
			}

			go func() {
				wg.Wait()
				close(results)
			}()

			for res := range results {
				items[res.idx] = res.item
			}
			return items, nil
		case "track":
			tracks, err := lfm.GetWeeklyTracks(username, from, to)
			if err != nil {
				return nil, err
			}
			if limit > 0 && len(tracks) > limit {
				tracks = tracks[:limit]
			}
			items := make([]TopCollageItem, 0, len(tracks))
			for _, t := range tracks {
				plays, _ := strconv.Atoi(t.Playcount)
				artistName := strings.TrimSpace(t.Artist.Text)
				if artistName == "" {
					artistName = strings.TrimSpace(t.Artist.Name)
				}
				items = append(items, TopCollageItem{
					Title:     t.Name,
					Subtitle:  artistName,
					Playcount: plays,
					ImageURL:  bestImageURL(t.Image),
				})
			}
			return items, nil
		default:
			return nil, fmt.Errorf("unsupported collage type")
		}
	}

	switch collageType {
	case "album":
		albums, err := lfm.GetTopAlbums(username, period, limit)
		if err != nil {
			return nil, err
		}
		items := make([]TopCollageItem, 0, len(albums))
		for _, a := range albums {
			plays, _ := strconv.Atoi(a.Playcount)
			items = append(items, TopCollageItem{
				Title:     a.Name,
				Subtitle:  a.Artist.Name,
				Playcount: plays,
				ImageURL:  bestImageURL(a.Image),
			})
		}
		return items, nil
	case "artist":
		artists, err := lfm.GetTopArtists(username, period, limit)
		if err != nil {
			return nil, err
		}
		type artistResult struct {
			idx  int
			item TopCollageItem
		}
		items := make([]TopCollageItem, len(artists))
		results := make(chan artistResult, len(artists))
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup

		for i, a := range artists {
			wg.Add(1)
			go func(idx int, artist topArtist) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				plays, _ := strconv.Atoi(artist.Playcount)
				imageURL := lfm.ResolveArtistImage(artist.Name, bestImageURL(artist.Image))
				results <- artistResult{idx: idx, item: TopCollageItem{
					Title:     artist.Name,
					Playcount: plays,
					ImageURL:  imageURL,
				}}
			}(i, a)
		}

		go func() {
			wg.Wait()
			close(results)
		}()

		for res := range results {
			items[res.idx] = res.item
		}
		return items, nil
	case "track":
		tracks, err := lfm.GetTopTracks(username, period, limit)
		if err != nil {
			return nil, err
		}
		items := make([]TopCollageItem, 0, len(tracks))
		for _, t := range tracks {
			plays, _ := strconv.Atoi(t.Playcount)
			items = append(items, TopCollageItem{
				Title:     t.Name,
				Subtitle:  t.Artist.Name,
				Playcount: plays,
				ImageURL:  bestImageURL(t.Image),
			})
		}
		return items, nil
	default:
		return nil, fmt.Errorf("unsupported collage type")
	}
}

const (
	methodTopAlbums  = "user.gettopalbums"
	methodTopArtists = "user.gettopartists"
	methodTopTracks  = "user.gettoptracks"
)

func (lfm *LastFM) getTop(method, username, period string, limit int) ([]byte, error) {
	if period == "" {
		period = "overall"
	}

	response, err := httpclient.Request(lastFMAPI, httpclient.RequestParams{
		Method: "GET",
		Query: map[string]string{
			"method":  method,
			"user":    username,
			"api_key": lfm.resolvedAPIKey(),
			"period":  period,
			"limit":   strconv.Itoa(limit),
			"format":  "json",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("error requesting top items: %w", sanitizeLastFMError(err, lfm.resolvedAPIKey()))
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", response.StatusCode)
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("error reading top items body: %w", err)
	}

	if bytes.Contains(body, []byte("\"error\"")) {
		return nil, errors.New("lastFM error")
	}

	return body, nil
}

func (lfm *LastFM) GetWeeklyAlbums(username string, from, to int64) ([]weeklyAlbum, error) {
	body, err := lfm.getWeekly("user.getweeklyalbumchart", username, from, to)
	if err != nil {
		return nil, err
	}

	var response weeklyAlbumsResponse
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&response); err != nil {
		return nil, fmt.Errorf("error decoding weekly albums: %w", err)
	}
	if response.WeeklyAlbumChart == nil {
		return nil, errors.New("no weekly albums")
	}
	return response.WeeklyAlbumChart.Albums, nil
}

func (lfm *LastFM) GetWeeklyArtists(username string, from, to int64) ([]weeklyArtist, error) {
	body, err := lfm.getWeekly("user.getweeklyartistchart", username, from, to)
	if err != nil {
		return nil, err
	}

	var response weeklyArtistsResponse
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&response); err != nil {
		return nil, fmt.Errorf("error decoding weekly artists: %w", err)
	}
	if response.WeeklyArtistChart == nil {
		return nil, errors.New("no weekly artists")
	}
	return response.WeeklyArtistChart.Artists, nil
}

func (lfm *LastFM) GetWeeklyTracks(username string, from, to int64) ([]weeklyTrack, error) {
	body, err := lfm.getWeekly("user.getweeklytrackchart", username, from, to)
	if err != nil {
		return nil, err
	}

	var response weeklyTracksResponse
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&response); err != nil {
		return nil, fmt.Errorf("error decoding weekly tracks: %w", err)
	}
	if response.WeeklyTrackChart == nil {
		return nil, errors.New("no weekly tracks")
	}
	return response.WeeklyTrackChart.Tracks, nil
}

func (lfm *LastFM) getWeekly(method, username string, from, to int64) ([]byte, error) {
	response, err := httpclient.Request(lastFMAPI, httpclient.RequestParams{
		Method: "GET",
		Query: map[string]string{
			"method":  method,
			"user":    username,
			"api_key": lfm.resolvedAPIKey(),
			"from":    strconv.FormatInt(from, 10),
			"to":      strconv.FormatInt(to, 10),
			"format":  "json",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("error requesting weekly items: %w", sanitizeLastFMError(err, lfm.resolvedAPIKey()))
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", response.StatusCode)
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("error reading weekly items body: %w", err)
	}

	if bytes.Contains(body, []byte("\"error\"")) {
		return nil, errors.New("lastFM error")
	}

	return body, nil
}

func parseCustomPeriodRange(period string) (int64, int64, bool) {
	parts := strings.Split(period, ":")
	if len(parts) != 4 || parts[0] != "range" {
		return 0, 0, false
	}
	from, err1 := strconv.ParseInt(parts[1], 10, 64)
	to, err2 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || to <= from {
		return 0, 0, false
	}
	return from, to, true
}
