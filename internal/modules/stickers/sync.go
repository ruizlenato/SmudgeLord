package stickers

import (
	"log/slog"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
)

var (
	packSyncAttempts = make(map[int64]uint64)
	nextPackSyncID   uint64
)

func validateUserPacks(b *gotgbot.Bot, userID int64) []ValidatedPack {
	return validateUserPacksWithSets(b, userID, nil)
}

func validateUserPacksWithSets(b *gotgbot.Bot, userID int64, knownSets map[string]stickerSetLookup) []ValidatedPack {
	packs, err := getUserPacks(userID)
	if err != nil || len(packs) == 0 {
		return nil
	}

	sets := lookupStickerSets(b, stickerPackNames(packs), knownSets)

	valid := make([]ValidatedPack, 0, len(packs))
	for _, pack := range packs {
		lookup := sets[pack.PackName]
		if lookup.err != nil {
			continue
		}
		set := lookup.set
		if set == nil {
			slog.Debug("Cleaning up stale pack from database", "packName", pack.PackName, "userID", userID)
			if delErr := deletePackByName(userID, pack.PackName); delErr != nil {
				slog.Warn("Failed to delete stale pack", "packName", pack.PackName, "userID", userID, "error", delErr)
			}
			continue
		}
		valid = append(valid, ValidatedPack{StickerPack: pack, Title: set.Title, StickerCount: len(set.Stickers)})
	}
	if len(valid) == 0 {
		return nil
	}
	return valid
}

type ValidatedPack struct {
	StickerPack
	Title        string
	StickerCount int
}

func invalidatePackSync(userID int64) {
	packSyncMu.Lock()
	defer packSyncMu.Unlock()
	delete(packSyncedAt, userID)
	delete(packSyncAttempts, userID)
}

func syncUserPacks(b *gotgbot.Bot, userID int64) (map[string]stickerSetLookup, error) {
	now := time.Now()
	packSyncMu.Lock()
	if syncedAt, ok := packSyncedAt[userID]; ok && now.Sub(syncedAt) < packSyncTTL {
		packSyncMu.Unlock()
		return nil, nil
	}
	nextPackSyncID++
	attempt := nextPackSyncID
	packSyncAttempts[userID] = attempt
	packSyncMu.Unlock()
	defer func() {
		packSyncMu.Lock()
		defer packSyncMu.Unlock()
		if packSyncAttempts[userID] == attempt {
			delete(packSyncAttempts, userID)
		}
	}()

	dbPacks, err := getUserPacks(userID)
	if err != nil {
		return nil, err
	}
	packNames, syncErr := stickerSetCandidates(b, userID)
	names := stickerPackNames(dbPacks)
	dbPackSet := make(map[string]struct{}, len(dbPacks))
	for _, name := range names {
		dbPackSet[name] = struct{}{}
	}
	for _, name := range packNames {
		if _, exists := dbPackSet[name]; !exists {
			names = append(names, name)
		}
	}
	knownSets := lookupStickerSets(b, names, nil)
	count := len(dbPacks)
	for _, name := range names {
		lookup := knownSets[name]
		if lookup.err != nil {
			if syncErr == nil {
				syncErr = lookup.err
			}
			continue
		}
		if _, exists := dbPackSet[name]; exists {
			if lookup.set == nil {
				if err := deletePackByName(userID, name); err != nil {
					if syncErr == nil {
						syncErr = err
					}
				} else {
					count--
				}
			}
		} else if lookup.set != nil && count < maxPacks {
			if err := createPack(userID, name); err != nil {
				if syncErr == nil {
					syncErr = err
				}
			} else {
				count++
			}
		}
	}
	if syncErr != nil {
		return knownSets, syncErr
	}

	packSyncMu.Lock()
	defer packSyncMu.Unlock()
	if packSyncAttempts[userID] != attempt {
		return knownSets, nil
	}
	if len(packSyncedAt) >= maxPackSyncEntries {
		for uid, ts := range packSyncedAt {
			if time.Since(ts) >= packSyncTTL {
				delete(packSyncedAt, uid)
			}
		}
		if len(packSyncedAt) >= maxPackSyncEntries {
			clear(packSyncedAt)
		}
	}
	packSyncedAt[userID] = time.Now()

	return knownSets, nil
}
