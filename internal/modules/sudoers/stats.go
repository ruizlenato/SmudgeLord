package sudoers

import (
	"fmt"
	"maps"
	"runtime"
	runtimemetrics "runtime/metrics"
	"slices"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/ffmpeg"
	"github.com/ruizlenato/smudgelord/internal/metrics"
	"github.com/ruizlenato/smudgelord/internal/telegram"
)

func statsHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.EffectiveUser == nil || config.OwnerID <= 0 || ctx.EffectiveUser.Id != config.OwnerID {
		return nil
	}
	msg := ctx.EffectiveMessage
	if msg == nil || msg.SenderChat != nil || !telegram.IsPrivateChat(&msg.Chat) || msg.Chat.Id != config.OwnerID {
		return nil
	}
	_, err := b.SendMessage(config.OwnerID, statsReport(metrics.Read()), nil)
	return err
}

func statsReport(s metrics.Snapshot) string {
	samples := []runtimemetrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	runtimemetrics.Read(samples)
	heap := float64(samples[0].Value.Uint64()) / (1 << 20)
	var out strings.Builder
	fmt.Fprintf(&out, "SmudgeLord · since startup (%s)\nHeap %.1f MiB · %d goroutines\n", s.Uptime.Truncate(time.Second), heap, runtime.NumGoroutine())
	writeResults := func(label string, r metrics.Results) {
		fmt.Fprintf(&out, "%s: %d · %d complete, %d partial, %d failed, %d skipped\n", label, r.Total(), r.Complete, r.Partial, r.Failed, r.Skipped)
	}
	writeResults("Downloads", s.Downloads)
	writeResults("Deliveries", s.Deliveries)
	fmt.Fprintf(&out, "Shared requests: %d · reused uploads: %d\n", s.Shared, s.Reused)
	if s.Downloads.Total() > 0 {
		out.WriteString("Download latency")
		for _, p := range []int{50, 95, 99} {
			bound, within := s.Percentile(p)
			op := "≤"
			if !within {
				op = ">"
			}
			fmt.Fprintf(&out, " · p%d %s%s", p, op, bound)
		}
		out.WriteByte('\n')
	}
	fmt.Fprintf(&out, "Cache: %d hits, %d misses, %d errors", s.CacheHits, s.CacheMisses, s.CacheErrors)
	if n := s.CacheHits + s.CacheMisses; n != 0 {
		fmt.Fprintf(&out, " (%.1f%% hits)", 100*float64(s.CacheHits)/float64(n))
	}
	active, limit := ffmpeg.Activity()
	fmt.Fprintf(&out, "\nFFmpeg: %d/%d active, %d timeouts, %d other failures\n", active, limit, s.FFmpegTimeouts, s.FFmpegFailures)
	for _, name := range slices.Sorted(maps.Keys(s.Platforms)) {
		writeResults(name, s.Platforms[name])
	}
	return strings.TrimSpace(out.String())
}
