// Package cache provides a circuit-breaker-guarded Redis cache client.
package cache

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	fallbackMaxEntries        = 10000
	fallbackSweepEvery        = 1 * time.Minute
	fallbackFullSweepCooldown = 5 * time.Second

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
}

var fallbackStore = struct {
	mu          sync.RWMutex
	items       map[string]fallbackEntry
	lastSweepAt time.Time
}{
	items: make(map[string]fallbackEntry),
}

var fallbackCount atomic.Int64

var (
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

func setFallback(key string, value any, expiration time.Duration) {
	fallbackJanitorOnce.Do(startFallbackJanitor)

	if expiration <= 0 {
		expiration = time.Minute
	}

	now := time.Now()
	expiresAt := now.Add(expiration)

	fallbackStore.mu.Lock()
	if _, exists := fallbackStore.items[key]; !exists && len(fallbackStore.items) >= fallbackMaxEntries {
		if now.Sub(fallbackStore.lastSweepAt) >= fallbackFullSweepCooldown {
			evictFallbackEntriesLocked(now)
			fallbackStore.lastSweepAt = now
		}
		if len(fallbackStore.items) >= fallbackMaxEntries {
			slog.Warn("fallback cache full, skipping in-memory cache set", "key", key, "max_entries", fallbackMaxEntries)
			fallbackStore.mu.Unlock()
			return
		}
	}
	fallbackStore.items[key] = fallbackEntry{
		value:     valueAsString(value),
		expiresAt: expiresAt,
	}
	fallbackCount.Store(int64(len(fallbackStore.items)))
	fallbackStore.mu.Unlock()
}

func getFallback(key string) (string, bool) {
	if fallbackCount.Load() == 0 {
		return "", false
	}

	fallbackStore.mu.RLock()
	entry, ok := fallbackStore.items[key]
	fallbackStore.mu.RUnlock()
	if !ok {
		return "", false
	}

	if time.Now().After(entry.expiresAt) {
		fallbackStore.mu.Lock()
		if current, exists := fallbackStore.items[key]; exists {
			if time.Now().After(current.expiresAt) {
				delete(fallbackStore.items, key)
				fallbackCount.Store(int64(len(fallbackStore.items)))
				fallbackStore.mu.Unlock()
				return "", false
			}
			val := current.value
			fallbackStore.mu.Unlock()
			return val, true
		}
		fallbackStore.mu.Unlock()
		return "", false
	}

	return entry.value, true
}

func deleteFallback(key string) {
	if fallbackCount.Load() == 0 {
		return
	}

	fallbackStore.mu.RLock()
	_, exists := fallbackStore.items[key]
	fallbackStore.mu.RUnlock()
	if !exists {
		return
	}

	fallbackStore.mu.Lock()
	delete(fallbackStore.items, key)
	fallbackCount.Store(int64(len(fallbackStore.items)))
	fallbackStore.mu.Unlock()
}

func getFallbackBytes(key string) ([]byte, bool) {
	val, ok := getFallback(key)
	if !ok {
		return nil, false
	}
	return []byte(val), true
}

func startFallbackJanitor() {
	go func() {
		ticker := time.NewTicker(fallbackSweepEvery)
		defer ticker.Stop()

		for {
			select {
			case <-janitorStop:
				return
			case now := <-ticker.C:
				fallbackStore.mu.Lock()
				evictFallbackEntriesLocked(now)
				fallbackStore.lastSweepAt = now
				fallbackStore.mu.Unlock()
			}
		}
	}()
}

func evictFallbackEntriesLocked(now time.Time) {
	for key, entry := range fallbackStore.items {
		if now.After(entry.expiresAt) {
			delete(fallbackStore.items, key)
		}
	}
	fallbackCount.Store(int64(len(fallbackStore.items)))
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
	client := ensureRedisClient()
	if client == nil {
		setFallback(key, value, expiration)
		logCacheUnhealthy("cache client is not healthy, using in-memory fallback for " + opName)
		return nil
	}

	ctx, cancel := redisContext()
	defer cancel()

	err := client.Set(ctx, key, value, expiration).Err()
	if err != nil {
		markRedisUnhealthy()
		setFallback(key, value, expiration)
		return err
	}

	markRedisHealthy()
	deleteFallback(key)
	return nil
}

func getCacheValue[T any](key string, fromRedis func(*redis.StringCmd) (T, error), fromFallback func(string) (T, bool)) (T, error) {
	var zero T
	client := ensureRedisClient()
	if client != nil {
		ctx, cancel := redisContext()
		defer cancel()

		val, err := fromRedis(client.Get(ctx, key))
		if err != nil {
			if errors.Is(err, redis.Nil) {
				markRedisHealthy()
				return zero, nil
			}
			markRedisUnhealthy()
			if fallbackVal, ok := fromFallback(key); ok {
				return fallbackVal, nil
			}
			return zero, err
		}

		markRedisHealthy()
		deleteFallback(key)
		return val, nil
	}

	logCacheUnhealthy("cache client is not healthy, using in-memory fallback")

	if val, ok := fromFallback(key); ok {
		return val, nil
	}

	return zero, nil
}

func SetCache(key string, value any, expiration time.Duration) error {
	return setCacheValue(key, value, expiration, "SetCache")
}

func GetCache(key string) (string, error) {
	return getCacheValue(key, (*redis.StringCmd).Result, getFallback)
}

func SetCacheBytes(key string, value []byte, expiration time.Duration) error {
	return setCacheValue(key, value, expiration, "SetCacheBytes")
}

func GetCacheBytes(key string) ([]byte, error) {
	return getCacheValue(key, (*redis.StringCmd).Bytes, getFallbackBytes)
}

func DeleteCache(key string) error {
	deleteFallback(key)

	client := ensureRedisClient()
	if client == nil {
		logCacheUnhealthy("cache client is not healthy, skipping DeleteCache")
		return nil
	}

	ctx, cancel := redisContext()
	defer cancel()

	if err := client.Del(ctx, key).Err(); err != nil {
		markRedisUnhealthy()
		return err
	}
	markRedisHealthy()
	return nil
}
