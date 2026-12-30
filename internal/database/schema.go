package database

import (
	"database/sql"
	"fmt"
	"strings"
)

type schemaColumn struct {
	name         string
	declaredType string
	primaryKey   int
	notNull      bool
	defaultValue string
}

var requiredSchema = [...]struct {
	table   string
	rowidPK bool
	columns []schemaColumn
}{
	{"users", true, []schemaColumn{
		{name: "id", declaredType: "INTEGER", primaryKey: 1},
		{name: "language", declaredType: "TEXT", notNull: true, defaultValue: "'en_US'"},
		{name: "username", declaredType: "TEXT"},
		{name: "lastfm_username", declaredType: "TEXT"},
	}},
	{"chats", true, []schemaColumn{
		{name: "id", declaredType: "INTEGER", primaryKey: 1},
		{name: "language", declaredType: "TEXT", defaultValue: "'en_US'"},
		{name: "mediasAuto", declaredType: "BOOLEAN", defaultValue: "1"},
		{name: "mediasCaption", declaredType: "BOOLEAN", defaultValue: "1"},
		{name: "mediasErrors", declaredType: "BOOLEAN", defaultValue: "1"},
		{name: "mediasDeleteLink", declaredType: "BOOLEAN", defaultValue: "0"},
	}},
	{"afk", true, []schemaColumn{
		{name: "id", declaredType: "INTEGER", primaryKey: 1},
		{name: "username", declaredType: "TEXT"},
		{name: "first_name", declaredType: "TEXT"},
		{name: "reason", declaredType: "TEXT"},
		{name: "time", declaredType: "TIMESTAMP", defaultValue: "CURRENT_TIMESTAMP"},
		{name: "media", declaredType: "TEXT"},
	}},
	{"commandsDisabled", false, []schemaColumn{
		{name: "chat_id", declaredType: "INTEGER", primaryKey: 1},
		{name: "command", declaredType: "TEXT", primaryKey: 2, notNull: true},
	}},
	{"sticker_packs", true, []schemaColumn{
		{name: "id", declaredType: "INTEGER", primaryKey: 1},
		{name: "user_id", declaredType: "INTEGER", notNull: true},
		{name: "pack_name", declaredType: "TEXT", notNull: true},
		{name: "is_default", declaredType: "BOOLEAN", defaultValue: "0"},
	}},
	{"referrals", true, []schemaColumn{
		{name: "referrer_id", declaredType: "INTEGER", notNull: true},
		{name: "referred_id", declaredType: "INTEGER", primaryKey: 1},
		{name: "created_at", declaredType: "TIMESTAMP", defaultValue: "CURRENT_TIMESTAMP"},
	}},
	{"big_video_downloads", false, []schemaColumn{
		{name: "user_id", declaredType: "INTEGER", notNull: true},
		{name: "created_at", declaredType: "TIMESTAMP", defaultValue: "CURRENT_TIMESTAMP"},
	}},
}

func validateSchema(tx *sql.Tx) error {
	for _, required := range requiredSchema {
		if err := validateTable(tx, required.table, required.rowidPK); err != nil {
			return err
		}
		if err := validateTableColumns(tx, required.table, required.columns); err != nil {
			return err
		}
	}
	var stickerPackKey bool
	if err := tx.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM pragma_index_list('sticker_packs', 'main') AS indexes
		JOIN pragma_index_info(indexes.name, 'main') AS columns
		WHERE indexes."unique" = 1 AND indexes.partial = 0
		GROUP BY indexes.name
		HAVING COUNT(*) = 2 AND COUNT(DISTINCT CASE
			WHEN columns.name COLLATE NOCASE IN ('user_id', 'pack_name') THEN lower(columns.name)
		END) = 2
	)`).Scan(&stickerPackKey); err != nil {
		return fmt.Errorf("inspect sticker_packs unique key: %w", err)
	}
	if !stickerPackKey {
		return fmt.Errorf("sticker_packs is missing a unique key on (user_id, pack_name)")
	}
	return nil
}

func validateTable(tx *sql.Tx, table string, rowidPK bool) error {
	var kind string
	var withoutRowid bool
	err := tx.QueryRow(`SELECT type, wr FROM pragma_table_list
		WHERE schema = 'main' AND name = ? COLLATE NOCASE`, table).Scan(&kind, &withoutRowid)
	if err == sql.ErrNoRows {
		return fmt.Errorf("missing table %s", table)
	}
	if err != nil {
		return fmt.Errorf("inspect table %s: %w", table, err)
	}
	if kind != "table" || withoutRowid {
		return fmt.Errorf("%s must be a rowid table", table)
	}
	if rowidPK {
		var separatePK bool
		if err := tx.QueryRow(`SELECT EXISTS (
			SELECT 1 FROM pragma_index_list(?, 'main') WHERE origin = 'pk'
		)`, table).Scan(&separatePK); err != nil {
			return fmt.Errorf("inspect %s primary key: %w", table, err)
		}
		if separatePK {
			return fmt.Errorf("%s primary key must alias rowid", table)
		}
	}
	return nil
}

func validateTableColumns(tx *sql.Tx, table string, columns []schemaColumn) error {
	missing := make(map[string]schemaColumn, len(columns))
	for _, column := range columns {
		missing[strings.ToLower(column.name)] = column
	}
	rows, err := tx.Query(`SELECT name, type, pk, "notnull", dflt_value, hidden
		FROM pragma_table_xinfo(?, 'main')`, table)
	if err != nil {
		return fmt.Errorf("inspect %s columns: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, declaredType string
		var primaryKey, hidden int
		var notNull bool
		var defaultValue sql.NullString
		if err := rows.Scan(&name, &declaredType, &primaryKey, &notNull, &defaultValue, &hidden); err != nil {
			return fmt.Errorf("inspect %s columns: %w", table, err)
		}
		key := strings.ToLower(name)
		required, ok := missing[key]
		if !ok {
			if primaryKey != 0 {
				return fmt.Errorf("unexpected primary key column %s.%s", table, name)
			}
			continue
		}
		if hidden != 0 || primaryKey != required.primaryKey || (required.notNull && !notNull) ||
			!strings.EqualFold(declaredType, required.declaredType) {
			return fmt.Errorf("incompatible definition for %s.%s", table, name)
		}
		if required.defaultValue != "" {
			actual := defaultValue.String
			if required.defaultValue == "CURRENT_TIMESTAMP" {
				actual = strings.ToUpper(actual)
			}
			if actual != required.defaultValue {
				return fmt.Errorf("%s.%s must default to %s", table, name, required.defaultValue)
			}
		}
		delete(missing, key)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("inspect %s columns: %w", table, err)
	}
	for _, column := range columns {
		if _, ok := missing[strings.ToLower(column.name)]; ok {
			return fmt.Errorf("missing column %s.%s", table, column.name)
		}
	}
	return nil
}
