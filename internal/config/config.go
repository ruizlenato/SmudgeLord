// Package config loads and provides application configuration.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

const (
	defaultRedisAddr     = "localhost:6379"
	defaultWeatherAPIKey = "8de2d8b3a93542c9a2d8b3a935a2c909"
)

var (
	TelegramToken       string
	LogLevel            slog.Leveler = slog.LevelError
	LastFMKey           string
	DatabaseFile        string
	BotAPIURL           string
	WebhookURL          string
	WebhookPort         int
	WebhookListenerOnly bool
	Socks5Proxy         string
	Socks5Proxies       []string
	OwnerID             int64
	LogChannelID        int64
	RedisEnabled        = true
	RedisAddr           = defaultRedisAddr
	RedisPassword       string
	RedisDB             int
	WeatherAPIKey       = defaultWeatherAPIKey
)

func Load() error {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("error loading .env file", "error", err.Error())
	}

	TelegramToken = os.Getenv("TELEGRAM_TOKEN")
	if TelegramToken == "" {
		return errors.New(`missing required environment variable "TELEGRAM_TOKEN"`)
	}

	logLevelStr := os.Getenv("LOG_LEVEL")
	if logLevelStr == "" {
		logLevelStr = "ERROR"
	}
	LogLevel = parseLogLevel(strings.ToUpper(strings.TrimSpace(logLevelStr)))

	LastFMKey = os.Getenv("LASTFM_API_KEY")
	if LastFMKey == "" {
		return errors.New(`missing required environment variable "LASTFM_API_KEY"`)
	}

	DatabaseFile = os.Getenv("DATABASE_FILE")

	WebhookPort, _ = strconv.Atoi(os.Getenv("WEBHOOK_PORT"))
	if WebhookPort == 0 {
		WebhookPort = 8080
	}

	WebhookURL = os.Getenv("WEBHOOK_URL")
	WebhookListenerOnly, _ = strconv.ParseBool(os.Getenv("WEBHOOK_LISTENER_ONLY"))
	BotAPIURL = os.Getenv("BOTAPI_URL")

	Socks5Proxy = os.Getenv("SOCKS5_PROXY")
	Socks5Proxies = parseProxyList(Socks5Proxy)

	rawLogChannelID := os.Getenv("CHANNEL_LOG_ID")
	if rawLogChannelID == "" {
		return errors.New(`missing required environment variable "CHANNEL_LOG_ID"`)
	}
	logChannelID, err := strconv.ParseInt(rawLogChannelID, 10, 64)
	if err != nil || logChannelID == 0 {
		return fmt.Errorf(`invalid "CHANNEL_LOG_ID": %q`, rawLogChannelID)
	}
	LogChannelID = logChannelID

	rawOwnerID := os.Getenv("OWNER_ID")
	if rawOwnerID == "" {
		return errors.New(`missing required environment variable "OWNER_ID"`)
	}
	ownerID, err := strconv.ParseInt(rawOwnerID, 10, 64)
	if err != nil || ownerID == 0 {
		return fmt.Errorf(`invalid "OWNER_ID": %q`, rawOwnerID)
	}
	OwnerID = ownerID

	RedisEnabled = true
	if raw := strings.TrimSpace(os.Getenv("REDIS_ENABLED")); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf(`invalid "REDIS_ENABLED": %q`, raw)
		}
		RedisEnabled = enabled
	}
	RedisAddr = defaultRedisAddr
	RedisPassword = ""
	RedisDB = 0
	if RedisEnabled {
		if addr := strings.TrimSpace(os.Getenv("REDIS_ADDR")); addr != "" {
			RedisAddr = addr
		}
		RedisPassword = os.Getenv("REDIS_PASSWORD")

		if rawRedisDB := strings.TrimSpace(os.Getenv("REDIS_DB")); rawRedisDB != "" {
			redisDB, err := strconv.Atoi(rawRedisDB)
			if err != nil || redisDB < 0 {
				return fmt.Errorf(`invalid "REDIS_DB": %q`, rawRedisDB)
			}
			RedisDB = redisDB
		}
	}

	WeatherAPIKey = strings.TrimSpace(os.Getenv("WEATHER_API_KEY"))
	if WeatherAPIKey == "" {
		WeatherAPIKey = defaultWeatherAPIKey
	}

	return nil
}

func parseProxyList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	parts := strings.Split(raw, ",")
	proxies := make([]string, 0, len(parts))
	for _, part := range parts {
		proxy := strings.TrimSpace(part)
		if proxy == "" {
			continue
		}
		proxies = append(proxies, proxy)
	}

	return proxies
}

func parseLogLevel(level string) slog.Leveler {
	levels := map[string]slog.Level{
		"ERROR":   slog.LevelError,
		"INFO":    slog.LevelInfo,
		"DEBUG":   slog.LevelDebug,
		"WARNING": slog.LevelWarn,
		"WARN":    slog.LevelWarn,
	}

	l, ok := levels[level]
	if !ok {
		l = slog.LevelError
	}

	return l
}
