// Package lastfmapi implements a client for the Last.fm web API.
package lastfmapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/httpclient"
)

const lastFMAPI = "https://ws.audioscrobbler.com/2.0/"

func Init() *LastFM {
	return &LastFM{apiKey: config.LastFMKey}
}

func (lfm *LastFM) resolvedAPIKey() string {
	if lfm.apiKey != "" {
		return lfm.apiKey
	}
	return config.LastFMKey
}

func sanitizeLastFMError(err error, apiKey string) error {
	if err == nil || apiKey == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, apiKey) {
		return err
	}
	return errors.New(strings.ReplaceAll(msg, apiKey, "[REDACTED]"))
}

func (lfm *LastFM) GetUser(ctx context.Context, username string) error {
	apiKey := lfm.resolvedAPIKey()
	response, err := httpclient.RequestContext(ctx, lastFMAPI, httpclient.RequestParams{
		Method: "GET",
		Query: map[string]string{
			"method":  "user.getinfo",
			"user":    username,
			"api_key": apiKey,
			"format":  "json",
		},
	})

	if err != nil {
		return fmt.Errorf("error requesting user info: %w", sanitizeLastFMError(err, apiKey))
	}
	defer response.Body.Close()

	var userInfo userInfo
	err = json.NewDecoder(response.Body).Decode(&userInfo)
	if err != nil {
		return fmt.Errorf("error unmarshalling user info: %w", err)
	}

	if userInfo.User == nil {
		return errors.New("user not found")
	}
	return nil
}
