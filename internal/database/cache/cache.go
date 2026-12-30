// Package cache provides a circuit-breaker-guarded Redis cache client.
package cache

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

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
