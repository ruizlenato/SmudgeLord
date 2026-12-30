package stickers

import (
	"context"
	"errors"

	"github.com/ruizlenato/smudgelord/internal/database"
)

const maxPacks = 10

type StickerPack struct {
	ID        int64
	UserID    int64
	PackName  string
	IsDefault bool
}

func getUserPacks(userID int64) ([]StickerPack, error) {
	return getUserPacksContext(context.Background(), userID)
}

func getUserPacksContext(ctx context.Context, userID int64) ([]StickerPack, error) {
	rows, err := database.DB.QueryContext(ctx,
		"SELECT id, user_id, pack_name, is_default FROM sticker_packs WHERE user_id = ? ORDER BY id",
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var packs []StickerPack
	for rows.Next() {
		var pack StickerPack
		if err := rows.Scan(&pack.ID, &pack.UserID, &pack.PackName, &pack.IsDefault); err != nil {
			return nil, err
		}
		packs = append(packs, pack)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return packs, nil
}

func getUserPacksCount(userID int64) (int, error) {
	var count int
	err := database.DB.QueryRow("SELECT COUNT(*) FROM sticker_packs WHERE user_id = ?", userID).Scan(&count)
	return count, err
}

func createPack(userID int64, packName string) error {
	return createPackContext(context.Background(), userID, packName)
}

func createPackContext(ctx context.Context, userID int64, packName string) error {
	result, err := database.DB.ExecContext(ctx,
		"INSERT INTO sticker_packs (user_id, pack_name, is_default) SELECT ?, ?, 0 WHERE (SELECT COUNT(*) FROM sticker_packs WHERE user_id = ?) < ? ON CONFLICT(user_id, pack_name) DO NOTHING",
		userID, packName, userID, maxPacks,
	)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		var exists bool
		if err := database.DB.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM sticker_packs WHERE user_id = ? AND pack_name = ?)", userID, packName).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return errors.New("max packs reached")
		}
	}
	return nil
}

func clearDefaultPack(userID int64) error {
	_, err := database.DB.Exec("UPDATE sticker_packs SET is_default = 0 WHERE user_id = ?", userID)
	return err
}

func setDefaultPack(userID int64, packID int64) error {
	tx, err := database.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.Exec("UPDATE sticker_packs SET is_default = 0 WHERE user_id = ?", userID)
	if err != nil {
		return err
	}

	_, err = tx.Exec("UPDATE sticker_packs SET is_default = 1 WHERE id = ? AND user_id = ?", packID, userID)
	if err != nil {
		return err
	}

	return tx.Commit()
}

func deletePack(userID int64, packID int64) error {
	result, err := database.DB.Exec("DELETE FROM sticker_packs WHERE id = ? AND user_id = ?", packID, userID)
	if err != nil {
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return errors.New("pack not found")
	}

	return nil
}

func deletePackByName(userID int64, packName string) error {
	result, err := database.DB.Exec("DELETE FROM sticker_packs WHERE user_id = ? AND pack_name = ?", userID, packName)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return errors.New("pack not found")
	}
	return nil
}
