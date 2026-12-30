package cache

import (
	"container/list"
	"errors"
	"fmt"
	"hash/maphash"
	"sync"
	"time"
)

const fallbackMaxEntries = 10000

type fallbackEntry struct {
	value     string
	expiresAt time.Time
	position  *list.Element
}

var fallbackStore = struct {
	mu    sync.Mutex
	items map[string]fallbackEntry
	queue list.List
	sweep *time.Timer
}{
	items: make(map[string]fallbackEntry),
}

var (
	errFallbackFull = errors.New("in-memory fallback cache is full")
	cacheKeySeed    = maphash.MakeSeed()
	cacheKeyLocks   [256]sync.Mutex
)

func valueAsString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	default:
		return fmt.Sprint(v)
	}
}

func cacheKeyLock(key string) *sync.Mutex {
	return &cacheKeyLocks[maphash.String(cacheKeySeed, key)%uint64(len(cacheKeyLocks))]
}

func storeFallback(key string, entry fallbackEntry) error {
	if backend.Load() == nil && entry.expiresAt.IsZero() {
		clearFallback(key)
		return nil
	}

	fallbackStore.mu.Lock()
	defer fallbackStore.mu.Unlock()
	if current, exists := fallbackStore.items[key]; exists {
		entry.position = current.position
	} else {
		if len(fallbackStore.items) >= fallbackMaxEntries {
			return errFallbackFull
		}
		entry.position = fallbackStore.queue.PushBack(key)
	}
	fallbackStore.items[key] = entry
	if backend.Load() == nil && fallbackStore.sweep == nil {
		fallbackStore.sweep = time.AfterFunc(fallbackReconcileEvery, sweepMemory)
	}
	return nil
}

func loadFallback(key string) (fallbackEntry, bool) {
	fallbackStore.mu.Lock()
	defer fallbackStore.mu.Unlock()
	entry, ok := fallbackStore.items[key]
	if ok && !entry.hasValue() {
		if backend.Load() == nil {
			fallbackStore.queue.Remove(entry.position)
			delete(fallbackStore.items, key)
			return fallbackEntry{}, false
		}
		if !entry.expiresAt.IsZero() {
			entry = fallbackEntry{position: entry.position}
			fallbackStore.items[key] = entry
		}
	}
	return entry, ok
}

func (entry fallbackEntry) hasValue() bool {
	return time.Now().Before(entry.expiresAt)
}

func clearFallback(key string) {
	fallbackStore.mu.Lock()
	if entry, exists := fallbackStore.items[key]; exists {
		fallbackStore.queue.Remove(entry.position)
		delete(fallbackStore.items, key)
	}
	fallbackStore.mu.Unlock()
}

func stopMemorySweep() {
	fallbackStore.mu.Lock()
	defer fallbackStore.mu.Unlock()
	if fallbackStore.sweep != nil {
		fallbackStore.sweep.Stop()
		fallbackStore.sweep = nil
	}
}

func sweepMemory() {
	fallbackStore.mu.Lock()
	defer fallbackStore.mu.Unlock()
	if fallbackStore.sweep == nil || backend.Load() != nil {
		return
	}
	now := time.Now()
	for key, entry := range fallbackStore.items {
		if !now.Before(entry.expiresAt) {
			fallbackStore.queue.Remove(entry.position)
			delete(fallbackStore.items, key)
		}
	}
	if len(fallbackStore.items) == 0 {
		fallbackStore.sweep = nil
		return
	}
	fallbackStore.sweep.Reset(fallbackReconcileEvery)
}
