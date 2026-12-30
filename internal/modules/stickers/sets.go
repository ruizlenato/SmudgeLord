package stickers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
)

const (
	packCreateTimeout = 8 * time.Second
	packLookupTimeout = 3 * time.Second
)

var (
	errPackCreationUnconfirmed = errors.New("sticker pack creation unconfirmed")
	packCreationLocks          [64]sync.Mutex
)

func lockPackCreation(userID int64) func() {
	lock := &packCreationLocks[uint64(userID)%uint64(len(packCreationLocks))]
	lock.Lock()
	return lock.Unlock
}

func isPackCreationRejected(err error) bool {
	var telegramErr *gotgbot.TelegramError
	return errors.As(err, &telegramErr) && telegramErr.Code >= 400 && telegramErr.Code < 500 && telegramErr.Code != http.StatusRequestTimeout
}

type stickerSetLookup struct {
	set *gotgbot.StickerSet
	err error
}

func lookupStickerSet(b *gotgbot.Bot, name string, knownSets map[string]stickerSetLookup) stickerSetLookup {
	if lookup, ok := knownSets[name]; ok {
		return lookup
	}
	return lookupStickerSetContext(context.Background(), b, name)
}

func lookupStickerSetContext(ctx context.Context, b *gotgbot.Bot, name string) stickerSetLookup {
	set, err := b.GetStickerSetWithContext(ctx, name, nil)
	if err != nil {
		var telegramErr *gotgbot.TelegramError
		if errors.As(err, &telegramErr) && telegramErr.Code == http.StatusBadRequest &&
			(telegramErr.Description == "Bad Request: STICKERSET_INVALID" || telegramErr.Description == "STICKERSET_INVALID") {
			return stickerSetLookup{}
		}
		return stickerSetLookup{err: fmt.Errorf("get sticker set %s: %w", name, err)}
	}
	if set == nil {
		return stickerSetLookup{err: fmt.Errorf("empty sticker set response for %s", name)}
	}
	return stickerSetLookup{set: set}
}

func lookupStickerSets(b *gotgbot.Bot, names []string, knownSets map[string]stickerSetLookup) map[string]stickerSetLookup {
	lookups := make([]stickerSetLookup, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		if lookup, ok := knownSets[name]; ok {
			lookups[i] = lookup
			continue
		}
		wg.Go(func() {
			lookups[i] = lookupStickerSet(b, name, nil)
		})
	}
	wg.Wait()
	sets := make(map[string]stickerSetLookup, len(names))
	for i, name := range names {
		sets[name] = lookups[i]
	}
	return sets
}

func stickerPackNames(packs []StickerPack) []string {
	names := make([]string, len(packs))
	for i, pack := range packs {
		names[i] = pack.PackName
	}
	return names
}

func stickerSetCandidates(b *gotgbot.Bot, userID int64) ([]string, error) {
	return stickerSetCandidatesContext(context.Background(), b, userID)
}

func stickerSetCandidatesContext(ctx context.Context, b *gotgbot.Bot, userID int64) ([]string, error) {
	username := b.User.Username
	if username == "" {
		info, err := b.GetMeWithContext(ctx, nil)
		if err != nil {
			return nil, err
		}
		if info == nil || info.Username == "" {
			return nil, errors.New("bot username unavailable")
		}
		username = info.Username
	}
	suffix := fmt.Sprintf("%d_by_%s", userID, username)
	names := make([]string, 1, maxPacks+2)
	names[0] = "a_" + suffix
	for i := 0; i <= maxPacks; i++ {
		names = append(names, fmt.Sprintf("a_%d_%s", i, suffix))
	}
	return names, nil
}

func generateUniqueStickerSetName(b *gotgbot.Bot, userID int64) (string, error) {
	return generateUniqueStickerSetNameContext(context.Background(), b, userID)
}

func generateUniqueStickerSetNameContext(ctx context.Context, b *gotgbot.Bot, userID int64) (string, error) {
	packs, err := getUserPacksContext(ctx, userID)
	if err != nil {
		return "", err
	}
	if len(packs) >= maxPacks {
		return "", errNoStickerSetName
	}
	tracked := make(map[string]bool, len(packs))
	for _, pack := range packs {
		tracked[pack.PackName] = true
	}
	names, err := stickerSetCandidatesContext(ctx, b, userID)
	if err != nil {
		return "", err
	}
	for _, name := range append(names[1:], names[0]) {
		if tracked[name] {
			continue
		}
		lookup := lookupStickerSetContext(ctx, b, name)
		if lookup.err != nil {
			return "", lookup.err
		}
		if lookup.set == nil {
			return name, nil
		}
	}
	return "", errNoStickerSetName
}
