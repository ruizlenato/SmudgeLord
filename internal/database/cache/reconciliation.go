package cache

import (
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	fallbackBatchSize      = 64
	fallbackReconcileEvery = time.Second
)

func nextFallbackBatch() []string {
	fallbackStore.mu.Lock()
	defer fallbackStore.mu.Unlock()
	count := min(fallbackStore.queue.Len(), fallbackBatchSize)
	if count == 0 {
		return nil
	}
	keys := make([]string, 0, count)
	for range count {
		front := fallbackStore.queue.Front()
		keys = append(keys, front.Value.(string))
		fallbackStore.queue.MoveToBack(front)
	}
	return keys
}

func startFallbackJanitor() {
	go func() {
		ticker := time.NewTicker(fallbackReconcileEvery)
		defer ticker.Stop()

		for {
			select {
			case <-janitorStop:
				return
			case <-ticker.C:
				for _, key := range nextFallbackBatch() {
					select {
					case <-janitorStop:
						return
					default:
						reconcileFallbackKey(key)
					}
				}
			}
		}
	}()
}

func reconcileFallbackKey(key string) {
	lock := cacheKeyLock(key)
	if !lock.TryLock() {
		return
	}
	defer lock.Unlock()
	if entry, ok := loadFallback(key); ok {
		if client := ensureRedisClient(); client != nil {
			reconcileFallback(client, key, entry)
		}
	}
}

func reconcileFallback(client *redis.Client, key string, entry fallbackEntry) {
	ctx, cancel := redisContext()
	defer cancel()
	var err error
	if entry.hasValue() {
		err = client.Do(ctx, "SET", key, entry.value, "PXAT", entry.expiresAt.UnixMilli()).Err()
	} else {
		err = client.Del(ctx, key).Err()
	}
	if err != nil {
		markRedisUnhealthy()
		return
	}
	clearFallback(key)
	markRedisHealthy()
}
