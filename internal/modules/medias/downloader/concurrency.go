package downloader

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/lifecycle"
)

type MediaResult struct {
	Index   int
	Media   gotgbot.InputMedia
	Cleanup func()
	Err     error
}

const (
	maxConcurrentMediaPerPost = 4
	maxConcurrentMediaGlobal  = 12
)

var globalMediaDownloadSem = make(chan struct{}, maxConcurrentMediaGlobal)

func DownloadAllMedia[T any](items []T, download func(index int, item T) (gotgbot.InputMedia, func(), error)) []MediaResult {
	return DownloadAllMediaContext(lifecycle.ShutdownContext(), items, download)
}

func DownloadAllMediaContext[T any](ctx context.Context, items []T, download func(index int, item T) (gotgbot.InputMedia, func(), error)) []MediaResult {
	return downloadAllMediaWithLimits(ctx, items, maxConcurrentMediaPerPost, globalMediaDownloadSem, download)
}

func downloadAllMediaWithLimits[T any](ctx context.Context, items []T, perPostLimit int, globalSem chan struct{}, download func(index int, item T) (gotgbot.InputMedia, func(), error)) []MediaResult {
	if ctx == nil {
		ctx = context.Background()
	}
	ordered := make([]MediaResult, len(items))
	run := func(index int) {
		result := &ordered[index]
		result.Index = index
		if globalSem != nil {
			select {
			case globalSem <- struct{}{}:
				defer func() { <-globalSem }()
			case <-ctx.Done():
				result.Err = ctx.Err()
				return
			}
		}
		if err := ctx.Err(); err != nil {
			result.Err = err
			return
		}
		result.Media, result.Cleanup, result.Err = download(index, items[index])
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	workers := min(max(1, perPostLimit), len(items))
	for range workers {
		wg.Go(func() {
			for {
				index := int(next.Add(1) - 1)
				if index >= len(items) {
					return
				}
				run(index)
			}
		})
	}
	wg.Wait()
	return ordered
}

type CleanupGroup struct {
	mu        sync.Mutex
	closed    bool
	callbacks []func()
}

func (g *CleanupGroup) Add(cleanup func()) {
	if cleanup == nil {
		return
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		cleanup()
		return
	}
	g.callbacks = append(g.callbacks, cleanup)
	g.mu.Unlock()
}

func (g *CleanupGroup) Close() {
	g.mu.Lock()
	callbacks := g.callbacks
	g.callbacks = nil
	g.closed = true
	g.mu.Unlock()
	for i := len(callbacks) - 1; i >= 0; i-- {
		callbacks[i]()
	}
}

type CollectionPolicy uint8

const (
	RequireComplete CollectionPolicy = iota
	AllowPartial
	AllowPartialUnlessSizeOrDisk
)

type MediaCollection struct {
	Medias     []gotgbot.InputMedia
	Cleanup    func()
	Incomplete bool
	Failures   []MediaResult
	Err        error
}

func (c MediaCollection) FailureError() error {
	if c.Err != nil {
		return c.Err
	}
	failures := make([]error, 0, len(c.Failures))
	for _, failure := range c.Failures {
		failures = append(failures, failure.Err)
	}
	return errors.Join(failures...)
}

func CollectMediaResults(results []MediaResult, policy CollectionPolicy) MediaCollection {
	return CollectMediaResultsContext(lifecycle.ShutdownContext(), results, policy)
}

func CollectMediaResultsContext(ctx context.Context, results []MediaResult, policy CollectionPolicy) MediaCollection {
	var kept, discarded CleanupGroup
	var failures []error
	var canceled error
	collection := MediaCollection{Cleanup: kept.Close}
	for _, result := range results {
		if result.Err == nil && result.Media != nil {
			kept.Add(result.Cleanup)
			collection.Medias = append(collection.Medias, result.Media)
			continue
		}
		discarded.Add(result.Cleanup)
		if result.Err == nil {
			continue
		}
		collection.Failures = append(collection.Failures, MediaResult{Index: result.Index, Err: result.Err})
		failures = append(failures, result.Err)
		if errors.Is(result.Err, context.Canceled) {
			canceled = result.Err
			continue
		}
		_, diskFull := errors.AsType[*DiskSpaceError](result.Err)
		switch {
		case policy == RequireComplete && diskFull:
			collection.Err = result.Err
		case policy == AllowPartialUnlessSizeOrDisk && collection.Err == nil:
			if _, tooLarge := errors.AsType[*FileTooLargeError](result.Err); tooLarge || diskFull {
				collection.Err = result.Err
			}
		}
	}
	discarded.Close()
	if err := ctx.Err(); err != nil {
		collection.Err = err
	} else if canceled != nil {
		collection.Err = canceled
	}
	collection.Incomplete = len(failures) > 0 || collection.Err != nil
	if collection.Err != nil || policy == RequireComplete && collection.Incomplete || len(collection.Medias) == 0 {
		kept.Close()
		collection.Medias = nil
		if collection.Err == nil {
			collection.Err = errors.Join(failures...)
		}
	}
	return collection
}

type CooldownTracker struct {
	mu    sync.Mutex
	until map[string]time.Time
}

func (c *CooldownTracker) Active(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.until[key]
	if ok && time.Now().After(until) {
		delete(c.until, key)
		return false
	}
	return ok
}

func (c *CooldownTracker) Set(key string, duration time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if duration <= 0 {
		delete(c.until, key)
		return
	}
	if c.until == nil {
		c.until = make(map[string]time.Time)
	}
	c.until[key] = time.Now().Add(duration)
}
