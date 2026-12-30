// Package cache provides a circuit-breaker-guarded Redis cache client.
package cache

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ruizlenato/smudgelord/internal/metrics"
)

func setCacheValue(key string, value any, expiration time.Duration) error {
	fallbackTTL := expiration
	if fallbackTTL <= 0 {
		fallbackTTL = time.Minute
	}
	return mutateCache(key, func(ctx context.Context, client *redis.Client) error {
		return client.Set(ctx, key, value, expiration).Err()
	}, func(startedAt time.Time) fallbackEntry {
		return fallbackEntry{value: valueAsString(value), expiresAt: startedAt.Add(fallbackTTL)}
	})
}

func mutateCache(key string, write func(context.Context, *redis.Client) error, fallback func(time.Time) fallbackEntry) error {
	lock := cacheKeyLock(key)
	lock.Lock()
	defer lock.Unlock()

	startedAt := time.Now()
	r := backend.Load()
	client := r.client()
	if client != nil {
		ctx, cancel := context.WithTimeout(r.ctx, redisOpTimeout)
		err := write(ctx, client)
		cancel()
		if err == nil {
			clearFallback(key)
			return nil
		}
		markRedisUnhealthy(client)
		if fallbackErr := storeFallback(key, fallback(startedAt)); fallbackErr != nil {
			return errors.Join(err, fallbackErr)
		}
		return err
	}

	return storeFallback(key, fallback(startedAt))
}

var ErrRedisUnavailable = errors.New("cache backend unavailable")

func Lookup(key string) (string, bool, error) {
	return LookupWithLegacy(key, "")
}

func LookupWithLegacy(key, legacyKey string) (string, bool, error) {
	value, state, err := lookup(key)
	if err == nil && state == cacheMiss && legacyKey != "" {
		value, state, err = lookup(legacyKey)
	}
	metrics.RecordCache(state == cacheHit, err)
	return value, state == cacheHit, err
}

type lookupState uint8

const (
	cacheMiss lookupState = iota
	cacheHit
	cacheDeleted
)

func lookup(key string) (string, lookupState, error) {
	lock := cacheKeyLock(key)
	lock.Lock()
	defer lock.Unlock()

	if entry, ok := loadFallback(key); ok {
		if entry.hasValue() {
			return entry.value, cacheHit, nil
		}
		return "", cacheDeleted, nil
	}

	r := backend.Load()
	if r == nil {
		return "", cacheMiss, nil
	}
	client := r.client()
	if client == nil {
		return "", cacheMiss, ErrRedisUnavailable
	}

	ctx, cancel := context.WithTimeout(r.ctx, redisOpTimeout)
	defer cancel()
	value, err := client.Get(ctx, key).Result()
	if err == nil {
		return value, cacheHit, nil
	}
	if !errors.Is(err, redis.Nil) {
		markRedisUnhealthy(client)
		return "", cacheMiss, errors.Join(ErrRedisUnavailable, err)
	}

	return "", cacheMiss, nil
}

func SetCache(key string, value any, expiration time.Duration) error {
	return setCacheValue(key, value, expiration)
}

func SetCacheBytes(key string, value []byte, expiration time.Duration) error {
	return setCacheValue(key, value, expiration)
}

func LookupBytes(key string) ([]byte, bool, error) {
	value, found, err := Lookup(key)
	if !found {
		return nil, false, err
	}
	return []byte(value), true, nil
}

func DeleteCache(key string) error {
	return mutateCache(key, func(ctx context.Context, client *redis.Client) error {
		return client.Del(ctx, key).Err()
	}, func(time.Time) fallbackEntry {
		return fallbackEntry{}
	})
}
