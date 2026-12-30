package afk

import (
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/ruizlenato/smudgelord/internal/database"
)

type awayInfo struct {
	firstName string
	reason    string
	duration  time.Duration
	mediaType string
	mediaID   string
}

type awayRecord struct {
	id        int64
	username  string
	firstName string
	reason    string
	awayAt    time.Time
	mediaType string
	mediaID   string
}

var (
	afkCacheMu    sync.RWMutex
	afkCacheDB    *sql.DB
	afkByID       = make(map[int64]awayRecord)
	afkByUsername = make(map[string]int64)
)

func parseAFKMedia(media string) (string, string) {
	if mediaType, mediaID, found := strings.Cut(media, ":"); found && mediaID != "" {
		return mediaType, mediaID
	}
	return "", ""
}

func ensureAFKCacheLoaded() bool {
	afkCacheMu.RLock()
	if afkCacheDB != nil && afkCacheDB == database.DB {
		afkCacheMu.RUnlock()
		return true
	}
	afkCacheMu.RUnlock()

	afkCacheMu.Lock()
	defer afkCacheMu.Unlock()

	if database.DB == nil {
		return false
	}
	if afkCacheDB != nil && afkCacheDB == database.DB {
		return true
	}

	rows, err := database.DB.Query("SELECT id, username, first_name, reason, time, media FROM afk")
	if err != nil {
		slog.Error("Couldn't load AFK cache", "Error", err.Error())
		return false
	}
	defer rows.Close()

	byID := make(map[int64]awayRecord)
	byUsername := make(map[string]int64)

	for rows.Next() {
		var (
			id        int64
			username  sql.NullString
			firstName sql.NullString
			reason    sql.NullString
			afkTime   time.Time
			media     sql.NullString
		)
		if err := rows.Scan(&id, &username, &firstName, &reason, &afkTime, &media); err != nil {
			slog.Error("Couldn't scan AFK row", "Error", err.Error())
			continue
		}
		lowerUser := strings.ToLower(username.String)
		mediaType, mediaID := parseAFKMedia(media.String)
		byID[id] = awayRecord{
			id:        id,
			username:  lowerUser,
			firstName: firstName.String,
			reason:    reason.String,
			awayAt:    afkTime,
			mediaType: mediaType,
			mediaID:   mediaID,
		}
		if lowerUser != "" {
			byUsername[lowerUser] = id
		}
	}
	if err := rows.Err(); err != nil {
		slog.Error("Couldn't load AFK cache", "Error", err.Error())
		return false
	}

	afkByID = byID
	afkByUsername = byUsername
	afkCacheDB = database.DB
	return true
}

func getUserAway(userID int64) (awayInfo, bool) {
	if !ensureAFKCacheLoaded() {
		return awayInfo{}, false
	}

	afkCacheMu.RLock()
	rec, exists := afkByID[userID]
	afkCacheMu.RUnlock()
	if !exists {
		return awayInfo{}, false
	}

	return awayInfo{
		firstName: rec.firstName,
		reason:    rec.reason,
		duration:  time.Since(rec.awayAt),
		mediaType: rec.mediaType,
		mediaID:   rec.mediaID,
	}, true
}

func setUserAway(sender *gotgbot.User, reason, media string, awayAt time.Time) error {
	query := `
	INSERT INTO afk (id, username, first_name, reason, media, time) VALUES (?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
		username = excluded.username,
		first_name = excluded.first_name,
		reason = excluded.reason,
		media = excluded.media,
		time = excluded.time
	`

	if sender == nil {
		return nil
	}

	username := sender.Username
	if username != "" {
		username = "@" + strings.TrimPrefix(username, "@")
	}

	_, err := database.DB.Exec(query, sender.Id, username, sender.FirstName, reason, media, awayAt)
	if err != nil {
		return errors.New("Error setting AFK: " + err.Error())
	}

	afkCacheMu.Lock()
	if afkCacheDB == database.DB {
		if prev, exists := afkByID[sender.Id]; exists && prev.username != "" && afkByUsername[prev.username] == sender.Id {
			delete(afkByUsername, prev.username)
		}
		lowerUser := strings.ToLower(username)
		mediaType, mediaID := parseAFKMedia(media)
		afkByID[sender.Id] = awayRecord{
			id:        sender.Id,
			username:  lowerUser,
			firstName: sender.FirstName,
			reason:    reason,
			awayAt:    awayAt,
			mediaType: mediaType,
			mediaID:   mediaID,
		}
		if lowerUser != "" {
			afkByUsername[lowerUser] = sender.Id
		}
	}
	afkCacheMu.Unlock()

	return nil
}

func unsetUserAway(userID int64) error {
	_, err := database.DB.Exec("DELETE FROM afk WHERE id = ?", userID)
	if err != nil {
		return errors.New("Error unsetting AFK: " + err.Error())
	}

	afkCacheMu.Lock()
	if afkCacheDB == database.DB {
		if prev, exists := afkByID[userID]; exists {
			if prev.username != "" && afkByUsername[prev.username] == userID {
				delete(afkByUsername, prev.username)
			}
			delete(afkByID, userID)
		}
	}
	afkCacheMu.Unlock()

	return nil
}

func getIDFromUsername(username string) int64 {
	if !ensureAFKCacheLoaded() {
		return 0
	}

	afkCacheMu.RLock()
	id := afkByUsername[strings.ToLower(username)]
	afkCacheMu.RUnlock()
	return id
}
