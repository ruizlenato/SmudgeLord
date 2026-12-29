package lastfm

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func parseAliasList(raw string, defaults []string) map[string]bool {
	aliases := make(map[string]bool, len(defaults)+4)
	for _, d := range defaults {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" {
			aliases[d] = true
		}
	}

	for _, part := range strings.Split(raw, "|") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" {
			aliases[p] = true
		}
	}

	return aliases
}

func parseFlexiblePeriodToken(tok string, dayAliases, weekAliases, monthAliases, yearAliases map[string]bool) (string, bool) {
	tok = strings.TrimSpace(strings.ToLower(tok))
	if tok == "" {
		return "", false
	}

	m := periodTokenPattern.FindStringSubmatch(tok)
	if len(m) != 3 {
		return "", false
	}

	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return "", false
	}

	days := 0
	unit := m[2]
	switch {
	case dayAliases[unit]:
		days = n
	case weekAliases[unit]:
		days = n * 7
	case monthAliases[unit]:
		days = n * 30
	case yearAliases[unit]:
		days = n * 365
	default:
		return "", false
	}
	if days <= 0 {
		return "", false
	}

	to := time.Now().Unix()
	from := to - int64(days*24*60*60)
	if from <= 0 || to <= from {
		return "", false
	}

	return fmt.Sprintf("range:%d:%d:%s", from, to, tok), true
}

var periodTokenPattern = regexp.MustCompile(`^(\d+)\s*([\p{L}]+)$`)

func formatCollageCaption(firstName, telegramUsername, lastFMUsername string, gridSize int, collageType, period string) string {
	name := strings.TrimSpace(firstName)
	if name == "" {
		name = lastFMUsername
	}

	periodShort := map[string]string{
		"7day":    "1w",
		"1month":  "1m",
		"3month":  "3m",
		"6month":  "6m",
		"12month": "1y",
		"overall": "all",
	}[period]
	if strings.HasPrefix(period, "range:") {
		parts := strings.Split(period, ":")
		if len(parts) == 4 && strings.TrimSpace(parts[3]) != "" {
			periodShort = parts[3]
		}
	}
	if periodShort == "" {
		periodShort = period
	}

	return fmt.Sprintf("<a href='https://last.fm/user/%s'>%s</a>\n%dx%d, %s, %s",
		html.EscapeString(lastFMUsername),
		html.EscapeString(name),
		gridSize,
		gridSize,
		html.EscapeString(collageType),
		html.EscapeString(periodShort),
	)
}

func collageResultCacheKey(lastFMUsername, collageType, period string, gridSize int, withText bool) string {
	input := fmt.Sprintf("%s|%s|%s|%d|%t", strings.ToLower(strings.TrimSpace(lastFMUsername)), collageType, period, gridSize, withText)
	h := sha1.Sum([]byte(input))
	return "lastfm:collage:" + hex.EncodeToString(h[:])
}

func compactPeriodForCallback(period string) string {
	if strings.HasPrefix(period, "range:") {
		parts := strings.Split(period, ":")
		if len(parts) == 4 {
			token := strings.TrimSpace(parts[3])
			if token != "" {
				return "rel:" + token
			}
		}
	}
	return period
}
