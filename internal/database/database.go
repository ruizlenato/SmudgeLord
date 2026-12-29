// Package database manages the SQLite connection, schema, and migrations.
package database

import (
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

var DB *sql.DB

var AvailableLocales []string

type ChatMediaConfig struct {
	Caption    bool
	Auto       bool
	Errors     bool
	DeleteLink bool
}

const maxInMemoryCacheEntries = 50000

var (
	knownEntitiesMu  sync.RWMutex
	knownChats       = make(map[int64]struct{})
	knownUsers       = make(map[int64]string)
	mediaConfigCache = make(map[int64]ChatMediaConfig)
	mediaConfigLocks [64]sync.Mutex
)

func setBoundedCacheEntry[K comparable, V any](m map[K]V, key K, value V) {
	if _, exists := m[key]; !exists && len(m) >= maxInMemoryCacheEntries {
		clear(m)
	}
	m[key] = value
}

func resetKnownEntitiesCache() {
	knownEntitiesMu.Lock()
	clear(knownChats)
	clear(knownUsers)
	clear(mediaConfigCache)
	knownEntitiesMu.Unlock()
}

const mediaColumns = "mediasCaption, mediasAuto, mediasErrors, COALESCE(mediasDeleteLink, 0)"

func mediaConfigLock(chatID int64) *sync.Mutex {
	return &mediaConfigLocks[uint64(chatID)%uint64(len(mediaConfigLocks))]
}

func GetChatMediaConfig(chatID int64) (ChatMediaConfig, error) {
	mu := mediaConfigLock(chatID)
	mu.Lock()
	defer mu.Unlock()
	knownEntitiesMu.RLock()
	cfg, cached := mediaConfigCache[chatID]
	knownEntitiesMu.RUnlock()
	if cached {
		return cfg, nil
	}

	return readMediaConfig(chatID, DB.QueryRow("SELECT "+mediaColumns+" FROM chats WHERE id = ?", chatID))
}

func ToggleMediaConfig(chatID int64, option string) (ChatMediaConfig, error) {
	switch option {
	case "mediasCaption", "mediasAuto", "mediasErrors", "mediasDeleteLink":
	default:
		return ChatMediaConfig{}, fmt.Errorf("unknown media option %q", option)
	}
	mu := mediaConfigLock(chatID)
	mu.Lock()
	defer mu.Unlock()
	query := fmt.Sprintf("UPDATE chats SET %[1]s = NOT COALESCE(%[1]s, 0) WHERE id = ? RETURNING ", option)
	return readMediaConfig(chatID, DB.QueryRow(query+mediaColumns, chatID))
}

func readMediaConfig(chatID int64, row *sql.Row) (ChatMediaConfig, error) {
	var cfg ChatMediaConfig
	err := row.Scan(&cfg.Caption, &cfg.Auto, &cfg.Errors, &cfg.DeleteLink)
	if err != nil {
		knownEntitiesMu.Lock()
		delete(mediaConfigCache, chatID)
		knownEntitiesMu.Unlock()
		return cfg, err
	}

	SetChatMediaConfig(chatID, cfg)
	return cfg, nil
}

func SetChatMediaConfig(chatID int64, cfg ChatMediaConfig) {
	knownEntitiesMu.Lock()
	setBoundedCacheEntry(mediaConfigCache, chatID, cfg)
	knownEntitiesMu.Unlock()
}

func sqliteDSN(databaseFile string) string {
	sep := "?"
	if strings.Contains(databaseFile, "?") {
		sep = "&"
	}
	return databaseFile + sep + "_journal_mode=WAL&_busy_timeout=5000&_synchronous=NORMAL"
}

func Open(databaseFile string) error {
	db, err := sql.Open("sqlite3", sqliteDSN(databaseFile))
	if err != nil {
		return err
	}

	db.SetMaxOpenConns(1)

	if err = db.Ping(); err != nil {
		db.Close()
		return err
	}

	resetKnownEntitiesCache()
	DB = db
	return nil
}

func CreateBackupFile() (string, error) {
	if DB == nil {
		return "", fmt.Errorf("database is not initialized")
	}

	backupPath := filepath.Join(
		os.TempDir(),
		fmt.Sprintf("smudgelord-backup-%s.db", time.Now().UTC().Format("20060102-150405")),
	)

	if _, err := DB.Exec("PRAGMA wal_checkpoint(TRUNCATE);"); err != nil {
		return "", fmt.Errorf("wal checkpoint: %w", err)
	}

	escapedPath := strings.ReplaceAll(backupPath, "'", "''")
	if _, err := DB.Exec(fmt.Sprintf("VACUUM INTO '%s';", escapedPath)); err != nil {
		return "", fmt.Errorf("vacuum into backup file: %w", err)
	}

	return backupPath, nil
}

func CreateTables() error {
	query := `
		CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY,
			language TEXT NOT NULL DEFAULT 'en_US',
			username TEXT,
			lastfm_username TEXT
		);

		CREATE TABLE IF NOT EXISTS chats (
			id INTEGER PRIMARY KEY,
			language TEXT DEFAULT 'en_US',
			mediasAuto BOOLEAN DEFAULT 1,
			mediasCaption BOOLEAN DEFAULT 1,
			mediasErrors BOOLEAN DEFAULT 1,
			mediasDeleteLink BOOLEAN DEFAULT 0
		);

		CREATE TABLE IF NOT EXISTS afk (
			id INTEGER PRIMARY KEY,
			username TEXT,
			first_name TEXT,
			reason TEXT,
			time TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			media TEXT
		);
		CREATE INDEX IF NOT EXISTS idx_afk_username ON afk (lower(username));

		CREATE TABLE IF NOT EXISTS commandsDisabled (
			chat_id INTEGER,
			command TEXT NOT NULL,
			PRIMARY KEY (chat_id, command)
		);

		CREATE TABLE IF NOT EXISTS sticker_packs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			pack_name TEXT NOT NULL,
			is_default BOOLEAN DEFAULT 0,
			UNIQUE(user_id, pack_name)
		);

		CREATE TABLE IF NOT EXISTS referrals (
			referrer_id INTEGER NOT NULL,
			referred_id INTEGER PRIMARY KEY,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_referrals_referrer ON referrals (referrer_id);

		CREATE TABLE IF NOT EXISTS big_video_downloads (
			user_id INTEGER NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_big_video_downloads_user ON big_video_downloads (user_id, created_at);
	`
	if _, err := DB.Exec(query); err != nil {
		return err
	}
	return addMissingColumns()
}

func addMissingColumns() error {
	columns := []struct {
		table  string
		column string
		def    string
	}{
		{"afk", "media", "TEXT"},
		{"chats", "mediasDeleteLink", "BOOLEAN DEFAULT 0"},
	}
	for _, c := range columns {
		var exists int
		if err := DB.QueryRow("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", c.table, c.column).Scan(&exists); err != nil {
			return fmt.Errorf("couldn't inspect table %s: %w", c.table, err)
		}
		if exists > 0 {
			continue
		}
		if _, err := DB.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", c.table, c.column, c.def)); err != nil {
			return fmt.Errorf("couldn't add column %s.%s: %w", c.table, c.column, err)
		}
	}
	return nil
}

func Close() {
	if DB != nil {
		if err := DB.Close(); err != nil {
			slog.Error(
				"Error closing database",
				"error", err.Error(),
			)
		} else {
			fmt.Println("[!] — Database closed")
		}
	}
}

func UserMatchesUsername(userID int64, rawUsername string) bool {
	username := FormatUsername(rawUsername)
	knownEntitiesMu.RLock()
	cachedUsername, cached := knownUsers[userID]
	knownEntitiesMu.RUnlock()
	if cached && cachedUsername == username {
		return true
	}

	var savedUsername sql.NullString
	if err := DB.QueryRow("SELECT username FROM users WHERE id = ?", userID).Scan(&savedUsername); err != nil || savedUsername.String != username {
		return false
	}
	knownEntitiesMu.Lock()
	setBoundedCacheEntry(knownUsers, userID, username)
	knownEntitiesMu.Unlock()
	return true
}

func UpsertUser(userID int64, rawUsername, languageCode string) error {
	query := `
		INSERT INTO users (id, language, username) VALUES (?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET username = excluded.username
	`
	username := FormatUsername(rawUsername)
	language := getValidLanguage(languageCode)
	_, err := DB.Exec(query, userID, language, username)
	if err == nil {
		knownEntitiesMu.Lock()
		setBoundedCacheEntry(knownUsers, userID, username)
		knownEntitiesMu.Unlock()
	}
	return err
}

func GroupExists(chatID int64) bool {
	knownEntitiesMu.RLock()
	_, cached := knownChats[chatID]
	knownEntitiesMu.RUnlock()
	if cached {
		return true
	}

	var id int64
	if err := DB.QueryRow("SELECT id FROM chats WHERE id = ?", chatID).Scan(&id); err != nil {
		return false
	}
	knownEntitiesMu.Lock()
	setBoundedCacheEntry(knownChats, chatID, struct{}{})
	knownEntitiesMu.Unlock()
	return true
}

func InsertGroup(chatID int64) error {
	_, err := DB.Exec("INSERT OR IGNORE INTO chats (id) VALUES (?);", chatID)
	if err == nil {
		knownEntitiesMu.Lock()
		setBoundedCacheEntry(knownChats, chatID, struct{}{})
		knownEntitiesMu.Unlock()
	}
	return err
}

func FormatUsername(username string) string {
	if username == "" {
		return ""
	}
	return "@" + username
}

func getValidLanguage(langCode string) string {
	normalized := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(langCode, "-", "_")))
	if normalized == "" {
		return "en_US"
	}
	for _, locale := range AvailableLocales {
		if strings.ToLower(locale) == normalized {
			return locale
		}
	}
	base, _, _ := strings.Cut(normalized, "_")
	for _, locale := range AvailableLocales {
		localeBase, _, _ := strings.Cut(strings.ToLower(locale), "_")
		if localeBase == base {
			return locale
		}
	}
	return "en_US"
}
