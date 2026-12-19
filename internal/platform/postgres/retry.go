package postgres

import (
	"context"
	"math/rand/v2"
	"time"
)

// IsRetryable returns true for Postgres serialization failure (40001) or deadlock (40P01).
func IsRetryable(err error) bool {
	return IsSQLState(err, "40001") || IsSQLState(err, "40P01")
}

// RetryTx executes fn up to maxAttempts times on transient 40001/40P01 errors using jittered exponential backoff.
func RetryTx(ctx context.Context, maxAttempts int, fn func() error) error {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	var err error
	for attempt := range maxAttempts {
		err = fn()
		if err == nil || !IsRetryable(err) {
			return err
		}
		if attempt == maxAttempts-1 {
			return err
		}
		baseMs := 10 << attempt // 10ms, 20ms, 40ms, 80ms...
		if baseMs > 500 {
			baseMs = 500
		}
		jitter := time.Duration(rand.IntN(baseMs)+1) * time.Millisecond
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(jitter):
		}
	}
	return err
}
