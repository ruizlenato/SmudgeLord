package cache

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	unhealthyCooldown    = 5 * time.Second
	unhealthyLogInterval = 30 * time.Second
	redisOpTimeout       = time.Second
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

func newRedisClient(addr, password string, db int) *redis.Client {
	return redis.NewClient(&redis.Options{
		Addr:                  addr,
		Password:              password,
		DB:                    db,
		MaxRetries:            -1,
		DialerRetries:         1,
		DialTimeout:           redisOpTimeout,
		ReadTimeout:           redisOpTimeout,
		WriteTimeout:          redisOpTimeout,
		PoolTimeout:           redisOpTimeout,
		ContextTimeoutEnabled: true,
	})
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

	client := newRedisClient(addr, password, db)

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
		client = newRedisClient(addr, password, db)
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
