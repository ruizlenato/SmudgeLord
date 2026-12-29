// Package cache provides a circuit-breaker-guarded Redis cache client.
package cache

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	fallbackMaxEntries     = 10000
	fallbackBatchSize      = 64
	fallbackReconcileEvery = time.Second

	unhealthyCooldown    = 5 * time.Second
	unhealthyLogInterval = 30 * time.Second
	redisOpTimeout       = 2 * time.Second
)

var (
	rdbMu         sync.RWMutex
	rdb           *redis.Client
	redisAddr     string
	redisPassword string
	redisDB       int
	reconnectMu   sync.Mutex
)

var (
	redisConfigured      atomic.Bool
	clientInitialized    atomic.Bool
	redisHealthy         atomic.Bool
	unhealthyUntilNano   atomic.Int64
	lastUnhealthyLogNano atomic.Int64
)

type fallbackEntry struct {
	value     string
	expiresAt time.Time
	position  *list.Element
}

var fallbackStore = struct {
	mu    sync.Mutex
	items map[string]fallbackEntry
	queue list.List
}{
	items: make(map[string]fallbackEntry),
}

var (
	errFallbackFull     = errors.New("in-memory fallback cache is full")
	cacheKeySeed        = maphash.MakeSeed()
	cacheKeyLocks       [256]sync.Mutex
	fallbackJanitorOnce sync.Once
	janitorStop         = make(chan struct{})
	janitorStopOnce     sync.Once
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
	if !redisConfigured.Load() && entry.expiresAt.IsZero() {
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
	fallbackJanitorOnce.Do(startFallbackJanitor)
	return nil
}

func loadFallback(key string) (fallbackEntry, bool) {
	fallbackStore.mu.Lock()
	defer fallbackStore.mu.Unlock()
	entry, ok := fallbackStore.items[key]
	if ok && !entry.hasValue() {
		if !redisConfigured.Load() {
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

func redisContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), redisOpTimeout)
}

func currentRedisClient() *redis.Client {
	rdbMu.RLock()
	client := rdb
	rdbMu.RUnlock()
	return client
}

func RedisClient(addr string, password string, db int) error {
	reconnectMu.Lock()
	defer reconnectMu.Unlock()

	rdbMu.Lock()
	redisAddr = addr
	redisPassword = password
	redisDB = db
	rdbMu.Unlock()
	redisConfigured.Store(true)

	client := redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
	})

	ctx, cancel := redisContext()
	defer cancel()

	if _, err := client.Ping(ctx).Result(); err != nil {
		_ = client.Close()
		clientInitialized.Store(false)
		markRedisUnhealthy()
		return err
	}

	rdbMu.Lock()
	old := rdb
	rdb = client
	rdbMu.Unlock()
	if old != nil {
		_ = old.Close()
	}

	clientInitialized.Store(true)
	redisHealthy.Store(true)
	return nil
}

func Close() error {
	janitorStopOnce.Do(func() {
		close(janitorStop)
	})

	reconnectMu.Lock()
	defer reconnectMu.Unlock()

	redisConfigured.Store(false)
	clientInitialized.Store(false)
	redisHealthy.Store(false)

	rdbMu.Lock()
	client := rdb
	rdb = nil
	rdbMu.Unlock()

	if client != nil {
		return client.Close()
	}
	return nil
}

func redisReady() bool {
	if !clientInitialized.Load() {
		return false
	}
	if redisHealthy.Load() {
		return true
	}
	return time.Now().UnixNano() > unhealthyUntilNano.Load()
}

func ensureRedisClient() *redis.Client {
	client := currentRedisClient()
	if client != nil && redisReady() {
		return client
	}
	if !redisConfigured.Load() || time.Now().UnixNano() <= unhealthyUntilNano.Load() {
		return nil
	}

	reconnectMu.Lock()
	defer reconnectMu.Unlock()

	client = currentRedisClient()
	if client != nil && redisReady() {
		return client
	}
	if !redisConfigured.Load() || time.Now().UnixNano() <= unhealthyUntilNano.Load() {
		return nil
	}

	rdbMu.RLock()
	addr, password, db := redisAddr, redisPassword, redisDB
	rdbMu.RUnlock()

	if client == nil {
		client = redis.NewClient(&redis.Options{
			Addr:     addr,
			Password: password,
			DB:       db,
		})
	}

	ctx, cancel := redisContext()
	defer cancel()

	if _, err := client.Ping(ctx).Result(); err != nil {
		markRedisUnhealthy()
		if currentRedisClient() == nil {
			_ = client.Close()
		}
		return nil
	}

	rdbMu.Lock()
	if rdb == nil {
		rdb = client
	}
	rdbMu.Unlock()

	clientInitialized.Store(true)
	markRedisHealthy()
	return client
}

func markRedisHealthy() {
	if !redisHealthy.Swap(true) {
		slog.Info("Redis cache connection recovered")
	}
}

func markRedisUnhealthy() {
	redisHealthy.Store(false)
	unhealthyUntilNano.Store(time.Now().Add(unhealthyCooldown).UnixNano())
}

func logCacheUnhealthy(message string) {
	now := time.Now().UnixNano()
	last := lastUnhealthyLogNano.Load()
	if now-last < int64(unhealthyLogInterval) {
		return
	}
	if lastUnhealthyLogNano.CompareAndSwap(last, now) {
		slog.Info(message)
	}
}

func setCacheValue(key string, value any, expiration time.Duration, opName string) error {
	fallbackTTL := expiration
	if fallbackTTL <= 0 {
		fallbackTTL = time.Minute
	}
	return mutateCache(key, opName, func(ctx context.Context, client *redis.Client) error {
		return client.Set(ctx, key, value, expiration).Err()
	}, func(startedAt time.Time) fallbackEntry {
		return fallbackEntry{value: valueAsString(value), expiresAt: startedAt.Add(fallbackTTL)}
	})
}

func mutateCache(key, opName string, write func(context.Context, *redis.Client) error, fallback func(time.Time) fallbackEntry) error {
	lock := cacheKeyLock(key)
	lock.Lock()
	defer lock.Unlock()

	startedAt := time.Now()
	client := ensureRedisClient()
	if client != nil {
		ctx, cancel := redisContext()
		err := write(ctx, client)
		cancel()
		if err == nil {
			clearFallback(key)
			markRedisHealthy()
			return nil
		}
		markRedisUnhealthy()
		if fallbackErr := storeFallback(key, fallback(startedAt)); fallbackErr != nil {
			return errors.Join(err, fallbackErr)
		}
		return err
	}

	logCacheUnhealthy("cache client is not healthy, using in-memory fallback for " + opName)
	return storeFallback(key, fallback(startedAt))
}

func getCacheValue(key string) (string, bool, error) {
	lock := cacheKeyLock(key)
	lock.Lock()
	defer lock.Unlock()

	client := ensureRedisClient()
	if entry, ok := loadFallback(key); ok {
		if client != nil {
			reconcileFallback(client, key, entry)
		}
		if entry.hasValue() {
			return entry.value, true, nil
		}
		return "", false, nil
	}

	if client == nil {
		logCacheUnhealthy("cache client is not healthy, using in-memory fallback")
		return "", false, nil
	}

	ctx, cancel := redisContext()
	defer cancel()
	value, err := client.Get(ctx, key).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		markRedisUnhealthy()
		return "", false, err
	}
	markRedisHealthy()
	return value, err == nil, nil
}

func SetCache(key string, value any, expiration time.Duration) error {
	return setCacheValue(key, value, expiration, "SetCache")
}

func GetCache(key string) (string, error) {
	value, _, err := getCacheValue(key)
	return value, err
}

func SetCacheBytes(key string, value []byte, expiration time.Duration) error {
	return setCacheValue(key, value, expiration, "SetCacheBytes")
}

func GetCacheBytes(key string) ([]byte, error) {
	value, ok, err := getCacheValue(key)
	if !ok {
		return nil, err
	}
	return []byte(value), nil
}

func DeleteCache(key string) error {
	return mutateCache(key, "DeleteCache", func(ctx context.Context, client *redis.Client) error {
		return client.Del(ctx, key).Err()
	}, func(time.Time) fallbackEntry {
		return fallbackEntry{}
	})
}
