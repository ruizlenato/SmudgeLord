package lifecycle

import (
	"context"
	"sync"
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
