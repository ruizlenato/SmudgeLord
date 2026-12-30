package cache

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ruizlenato/smudgelord/internal/lifecycle"
)

const redisOpTimeout = time.Second

var (
	redisLifecycle sync.Mutex
	backend        atomic.Pointer[redisBackend]
)

type redisBackend struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan error
	failed  chan struct{}
	ready   atomic.Pointer[redis.Client]
	options redis.Options
}

func RedisClient(addr, password string, db int) error {
	redisLifecycle.Lock()
	if err := stopRedis(); err != nil {
		redisLifecycle.Unlock()
		return err
	}
	ctx, cancel := context.WithCancel(lifecycle.ShutdownContext())
	r := &redisBackend{
		ctx:    ctx,
		cancel: cancel,
		done:   make(chan error, 1),
		failed: make(chan struct{}, 1),
		options: redis.Options{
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
		},
	}
	backend.Store(r)
	stopMemorySweep()
	started := make(chan error, 1)
	go r.run(started)
	redisLifecycle.Unlock()
	return <-started
}

func Close() error {
	redisLifecycle.Lock()
	defer redisLifecycle.Unlock()
	err := stopRedis()
	stopMemorySweep()
	return err
}

func stopRedis() error {
	if r := backend.Swap(nil); r != nil {
		r.cancel()
		return <-r.done
	}
	return nil
}

func (r *redisBackend) client() *redis.Client {
	if r != nil && r.ctx.Err() == nil {
		return r.ready.Load()
	}
	return nil
}

func markRedisUnhealthy(client *redis.Client) {
	if r := backend.Load(); r != nil && r.ready.CompareAndSwap(client, nil) {
		r.failed <- struct{}{}
	}
}

func (r *redisBackend) connect() (*redis.Client, error) {
	ctx, cancel := context.WithTimeout(r.ctx, redisOpTimeout)
	defer cancel()
	opts := r.options
	network := "tcp"
	if strings.HasPrefix(opts.Addr, "/") {
		network = "unix"
	}
	dial := opts.NewDialer()
	conn, err := dial(ctx, network, opts.Addr)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	var used atomic.Bool
	opts.Dialer = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if used.CompareAndSwap(false, true) {
			return conn, nil
		}
		return dial(ctx, network, addr)
	}
	client := redis.NewClient(&opts)
	err = client.Ping(ctx).Err()
	stop()
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = client.Close()
		_ = conn.Close()
		return nil, err
	}
	return client, nil
}

func retryDelay(attempt int) time.Duration {
	steps := [...]time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}
	delay := steps[min(attempt, len(steps)-1)]
	return min(5*time.Minute, delay-delay/10+rand.N(delay/5))
}

func (r *redisBackend) run(initial chan<- error) {
	client, err := r.connect()
	r.ready.Store(client)
	initial <- err
	defer func() {
		r.ready.Store(nil)
		var err error
		if client != nil {
			err = client.Close()
		}
		r.done <- err
	}()
	ticker := time.NewTicker(fallbackReconcileEvery)
	defer ticker.Stop()
	var probe <-chan time.Time
	var started time.Time
	var attempts int
	schedule := func() {
		started = time.Now()
		attempts = 0
		probe = time.After(retryDelay(0))
	}
	if client == nil {
		schedule()
	}
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-r.failed:
			_ = client.Close()
			client = nil
			schedule()
			slog.Warn("Redis unavailable, using in-memory cache")
		case <-probe:
			attempts++
			next, err := r.connect()
			if err != nil {
				slog.Debug("Redis recovery probe failed", "attempt", attempts, "error", err)
				probe = time.After(retryDelay(attempts))
				continue
			}
			probe = nil
			client = next
			r.ready.Store(client)
			slog.Info("Redis cache connection recovered", "attempts", attempts, "downtime", time.Since(started))
			r.reconcileBatch()
		case <-ticker.C:
			r.reconcileBatch()
		}
	}
}
