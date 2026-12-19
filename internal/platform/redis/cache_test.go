package redisx_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	redisx "github.com/vrundupadhyay/payments/internal/platform/redis"
)

func TestCacheFailsOpenOnRedisError(t *testing.T) {
	deadClient := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:63999",
		DialTimeout: 50 * time.Millisecond,
	})
	defer func() { _ = deadClient.Close() }()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cache := redisx.NewIdempotencyCache(deadClient, logger, time.Hour)

	if got := cache.Get(context.Background(), "POST:/v1/transfers", "k1"); got != nil {
		t.Fatalf("expected nil fail-open on dead redis, got %+v", got)
	}
	cache.Set(context.Background(), "POST:/v1/transfers", "k1", redisx.CachedResponse{
		Fingerprint: "abc",
		StatusCode:  201,
		Body:        []byte(`{"ok":true}`),
	})
}
