package httpclient

import (
	"context"
	"math"
	"math/rand/v2"
	"time"
)

func RetryWithBackoffContext[T any](
	ctx context.Context,
	fn func(context.Context) (T, error),
	maxAttempts int,
	initialDelay time.Duration,
	maxDelay time.Duration,
	base float64,
) (T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	var result T
	var err error

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return result, ctxErr
		}

		result, err = fn(ctx)
		if err == nil {
			return result, nil
		}

		if attempt >= maxAttempts-1 {
			break
		}

		delay := computeBackoffDelay(initialDelay, maxDelay, base, attempt)
		delay = applyJitter(delay, maxDelay)
		if delay <= 0 {
			continue
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return result, ctx.Err()
		case <-timer.C:
		}
	}

	return result, err
}

func computeBackoffDelay(initialDelay, maxDelay time.Duration, base float64, attempt int) time.Duration {
	if initialDelay <= 0 {
		return 0
	}
	raw := float64(initialDelay) * math.Pow(base, float64(attempt))
	if maxDelay > 0 && raw > float64(maxDelay) {
		return maxDelay
	}
	return time.Duration(raw)
}

func applyJitter(delay, maxDelay time.Duration) time.Duration {
	if delay <= 0 {
		return 0
	}
	jittered := time.Duration(float64(delay) * (0.75 + rand.Float64()*0.5))
	if maxDelay > 0 && jittered > maxDelay {
		return maxDelay
	}
	return jittered
}

func RetryWithBackoff[T any](
	fn func() (T, error),
	maxAttempts int,
	initialDelay time.Duration,
	maxDelay time.Duration,
	base float64,
) (T, error) {
	return RetryWithBackoffContext(
		context.Background(),
		func(context.Context) (T, error) { return fn() },
		maxAttempts,
		initialDelay,
		maxDelay,
		base,
	)
}
