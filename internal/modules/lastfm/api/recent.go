package lastfmapi

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/ruizlenato/smudgelord/internal/httpclient"
)

type lastFMRecentTrack struct {
	Track      string
	Album      string
	Artist     string
	Image      string
	Playcount  int
	Nowplaying bool
	Trackloved bool
}

func (lfm *LastFM) GetRecentTrackAPI(username string) *recentTracks {
	response, err := httpclient.Request(lastFMAPI, httpclient.RequestParams{
		Method: "GET",
		Query: map[string]string{
			"method":   "user.getrecenttracks",
			"user":     username,
			"api_key":  lfm.resolvedAPIKey(),
			"limit":    "3",
			"extended": "1",
			"format":   "json",
		},
	})

	if err != nil || response == nil || response.Body == nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}

	var recentTracks recentTracks
	err = json.NewDecoder(response.Body).Decode(&recentTracks)
	if err != nil {
		slog.Error("Couldn't unmarshal recent tracks", "Error", err.Error())
	}
	return &recentTracks
}

func (lfm *LastFM) GetRecentTrack(methodType, username string) (lastFMRecentTrack, error) {
	var track string
	var artist string
	var album string
	var image string
	var playcount int
	var nowplaying bool
	var trackloved bool

	recentTracks := lfm.GetRecentTrackAPI(username)

	if recentTracks == nil {
		return lastFMRecentTrack{}, fmt.Errorf("lastFM error")
	}
	if recentTracks.RecentTracks == nil || recentTracks.RecentTracks.Track == nil || len(*recentTracks.RecentTracks.Track) < 1 {
		return lastFMRecentTrack{}, fmt.Errorf("no recent tracks")
	}

	firstTrack := (*recentTracks.RecentTracks.Track)[0]
	image = bestImageURL(firstTrack.Image)
	artist = firstTrack.Artist.Name
	nowplaying = firstTrack.Attr.Nowplaying != ""
	trackloved = firstTrack.Loved == "1"

	switch methodType {
	case "track":
		track = firstTrack.Name
		playcount = lfm.PlayCount(recentTracks, methodType)
	case "album":
		album = firstTrack.Album.Text
		playcount = lfm.PlayCount(recentTracks, methodType)
	case "artist":
		playcount = lfm.PlayCount(recentTracks, methodType)
	}

	return lastFMRecentTrack{Track: track, Album: album, Artist: artist, Image: image, Playcount: playcount, Nowplaying: nowplaying, Trackloved: trackloved}, nil
}

func (lfm *LastFM) PlayCount(recentTracks *recentTracks, method string) int {
	if recentTracks == nil || recentTracks.RecentTracks == nil || recentTracks.RecentTracks.Track == nil || len(*recentTracks.RecentTracks.Track) == 0 || recentTracks.RecentTracks.Attr.User == nil {
		return 0
	}
	username := *recentTracks.RecentTracks.Attr.User
	firstTrack := (*recentTracks.RecentTracks.Track)[0]
	artist := firstTrack.Artist.Name
	var methodValue string

	switch method {
	case "track":
		methodValue = firstTrack.Name
	case "album":
		methodValue = firstTrack.Album.Text
	case "artist":
		methodValue = firstTrack.Artist.Name
	}

	response, err := httpclient.Request(lastFMAPI, httpclient.RequestParams{
		Method: "GET",
		Query: map[string]string{
			"method":  fmt.Sprintf("%s.getinfo", method),
			"user":    username,
			"api_key": lfm.resolvedAPIKey(),
			"artist":  artist,
			method:    methodValue,
			"format":  "json",
		},
	})

	if err != nil {
		slog.Error("Couldn't request get info",
			"Error", err.Error())
		return 0
	}
	defer response.Body.Close()

	var getInfo getInfo
	err = json.NewDecoder(response.Body).Decode(&getInfo)
	if err != nil {
		slog.Error("Couldn't unmarshal get info",
			"Error", err.Error())
	}

	var userPlaycount int
	switch method {
	case "track":
		userPlaycount, _ = strconv.Atoi(getInfo.Track.UserPlaycount)
	case "album":
		userPlaycount = getInfo.Album.Userplaycount
	case "artist":
		userPlaycount, _ = strconv.Atoi(getInfo.Artist.Stats.Userplaycount)
	}

	if userPlaycount == 0 {
		return 1
	}

	return userPlaycount
}
