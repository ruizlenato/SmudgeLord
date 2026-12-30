package lifecycle

import (
	"context"
	"sync"
	"time"
)

var (
	shutdownCtx = context.Background()
	shutdownMu  sync.RWMutex
)

func SetShutdownContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	shutdownMu.Lock()
	shutdownCtx = ctx
	shutdownMu.Unlock()
}

func ShutdownContext() context.Context {
	shutdownMu.RLock()
	defer shutdownMu.RUnlock()
	return shutdownCtx
}

func Wait(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return ctx.Err()
	}
}
