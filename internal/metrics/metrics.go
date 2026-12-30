package metrics

import (
	"context"
	"errors"
	"maps"
	"sync"
	"sync/atomic"
	"time"
)

type Outcome uint8

const (
	Failed Outcome = iota
	Complete
	Partial
	Skipped
)

type Results struct{ Complete, Partial, Failed, Skipped uint64 }

func (r *Results) add(outcome Outcome) {
	switch outcome {
	case Complete:
		r.Complete++
	case Partial:
		r.Partial++
	case Skipped:
		r.Skipped++
	default:
		r.Failed++
	}
}

func (r Results) Total() uint64 { return r.Complete + r.Partial + r.Failed + r.Skipped }

var bounds = [...]time.Duration{
	50 * time.Millisecond, 100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond,
	time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second,
	time.Minute, 2 * time.Minute, 5 * time.Minute,
}

type Snapshot struct {
	Uptime                              time.Duration
	Downloads, Deliveries               Results
	Platforms                           map[string]Results
	CacheHits, CacheMisses, CacheErrors uint64
	Shared, Reused                      uint64
	FFmpegFailures, FFmpegTimeouts      uint64
	latency                             [len(bounds) + 1]uint64
}

func (s Snapshot) Percentile(p int) (time.Duration, bool) {
	if s.Downloads.Total() == 0 || p < 1 || p > 100 {
		return 0, false
	}
	target := (s.Downloads.Total()*uint64(p) + 99) / 100
	var cumulative uint64
	for i, bound := range bounds {
		cumulative += s.latency[i]
		if cumulative >= target {
			return bound, true
		}
	}
	return bounds[len(bounds)-1], false
}

var (
	started                   = time.Now()
	mu                        sync.Mutex
	totals                    = Snapshot{Platforms: make(map[string]Results)}
	hits, misses, cacheErrors atomic.Uint64
)

func RecordCache(found bool, err error) {
	switch {
	case err != nil:
		cacheErrors.Add(1)
	case found:
		hits.Add(1)
	default:
		misses.Add(1)
	}
}

func RecordDownload(platform string, outcome Outcome, elapsed time.Duration) {
	switch platform {
	case "BlueSky", "Facebook", "Instagram", "Pinterest", "Reddit", "Substack", "Threads", "TikTok", "Twitter/X", "XiaoHongShu", "YouTube":
	default:
		platform = "Other"
	}
	mu.Lock()
	defer mu.Unlock()
	totals.Downloads.add(outcome)
	result := totals.Platforms[platform]
	result.add(outcome)
	totals.Platforms[platform] = result
	i := 0
	for i < len(bounds) && elapsed > bounds[i] {
		i++
	}
	totals.latency[i]++
}

func RecordDelivery(outcome Outcome) {
	mu.Lock()
	defer mu.Unlock()
	totals.Deliveries.add(outcome)
}

func RecordShared() {
	mu.Lock()
	defer mu.Unlock()
	totals.Shared++
}

func RecordReuse() {
	mu.Lock()
	defer mu.Unlock()
	totals.Reused++
}

func RecordFFmpegError(err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if errors.Is(err, context.DeadlineExceeded) {
		totals.FFmpegTimeouts++
	} else {
		totals.FFmpegFailures++
	}
}

func Read() Snapshot {
	mu.Lock()
	defer mu.Unlock()
	s := totals
	s.Uptime = time.Since(started)
	s.Platforms = maps.Clone(totals.Platforms)
	s.CacheHits = hits.Load()
	s.CacheMisses = misses.Load()
	s.CacheErrors = cacheErrors.Load()
	return s
}
