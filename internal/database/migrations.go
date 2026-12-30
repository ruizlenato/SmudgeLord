package database

import (
	"database/sql"
	"fmt"
)

var schemaMigrations = [...]func(*sql.Tx) error{
	createBaselineSchema,
	addLegacyColumns,
}

func CreateTables() error {
	if DB == nil {
		return fmt.Errorf("database is not initialized")
	}
	tx, err := DB.Begin()
	if err != nil {
		return fmt.Errorf("begin schema migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var version int
	if err := tx.QueryRow("PRAGMA main.user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	latest := len(schemaMigrations)
	if version > latest {
		return fmt.Errorf("database schema version %d is newer than supported version %d", version, latest)
	}
	if version < 0 {
		return fmt.Errorf("invalid database schema version %d", version)
	}
	for version < latest {
		next := version + 1
		if err := schemaMigrations[version](tx); err != nil {
			return fmt.Errorf("migrate schema to version %d: %w", next, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA main.user_version = %d", next)); err != nil {
			return fmt.Errorf("set schema version %d: %w", next, err)
		}
		version = next
	}
	if err := validateSchema(tx); err != nil {
		return fmt.Errorf("validate schema version %d: %w", version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit schema migration: %w", err)
	}
	return nil
}

func createBaselineSchema(tx *sql.Tx) error {
	_, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS main.users (
			id INTEGER PRIMARY KEY,
			language TEXT NOT NULL DEFAULT 'en_US',
			username TEXT,
			lastfm_username TEXT
		);

		CREATE TABLE IF NOT EXISTS main.chats (
			id INTEGER PRIMARY KEY,
			language TEXT DEFAULT 'en_US',
			mediasAuto BOOLEAN DEFAULT 1,
			mediasCaption BOOLEAN DEFAULT 1,
			mediasErrors BOOLEAN DEFAULT 1
		);

		CREATE TABLE IF NOT EXISTS main.afk (
			id INTEGER PRIMARY KEY,
			username TEXT,
			first_name TEXT,
			reason TEXT,
			time TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS main.idx_afk_username ON afk (lower(username));

		CREATE TABLE IF NOT EXISTS main.commandsDisabled (
			chat_id INTEGER,
			command TEXT NOT NULL,
			PRIMARY KEY (chat_id, command)
		);

		CREATE TABLE IF NOT EXISTS main.sticker_packs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			pack_name TEXT NOT NULL,
			is_default BOOLEAN DEFAULT 0,
			UNIQUE(user_id, pack_name)
		);

		CREATE TABLE IF NOT EXISTS main.referrals (
			referrer_id INTEGER NOT NULL,
			referred_id INTEGER PRIMARY KEY,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS main.idx_referrals_referrer ON referrals (referrer_id);

		CREATE TABLE IF NOT EXISTS main.big_video_downloads (
			user_id INTEGER NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS main.idx_big_video_downloads_user ON big_video_downloads (user_id, created_at);
	`)
	return err
}

func addLegacyColumns(tx *sql.Tx) error {
	columns := [...]struct {
		table  string
		column string
		def    string
	}{
		{"afk", "media", "TEXT"},
		{"chats", "mediasDeleteLink", "BOOLEAN DEFAULT 0"},
	}
	for _, c := range columns {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS (
			SELECT 1 FROM pragma_table_xinfo(?, 'main') WHERE name = ? COLLATE NOCASE
		)`, c.table, c.column).Scan(&exists); err != nil {
			return fmt.Errorf("inspect table %s: %w", c.table, err)
		}
		if !exists {
			if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE main.%s ADD COLUMN %s %s", c.table, c.column, c.def)); err != nil {
				return fmt.Errorf("add column %s.%s: %w", c.table, c.column, err)
			}
		}
	}
	return nil
}
