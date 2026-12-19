package ratelimit_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/vrundupadhyay/payments/internal/platform/ratelimit"
	redisx "github.com/vrundupadhyay/payments/internal/platform/redis"
)

func TestTokenBucketBurstAndRedisFailOpen(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	redisAddr := os.Getenv("TEST_REDIS_ADDR")
	if redisAddr == "" {
		redisAddr = "localhost:6379"
	}
	rc, err := redisx.NewClient(ctx, redisAddr)
	if err != nil {
		t.Skipf("redis unavailable: %v", err)
	}
	defer func() { _ = rc.Close() }()

	lim := ratelimit.NewLimiter(rc, logger)
	keySuffix := uuid.NewString()
	mw := lim.Middleware(20, 20, func(*http.Request) string { return "burst:" + keySuffix })(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	okCount, blockedCount := 0, 0
	for range 25 {
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil))
		if rec.Code == http.StatusOK {
			okCount++
		} else if rec.Code == http.StatusTooManyRequests {
			blockedCount++
		} else {
			t.Fatalf("unexpected status %d", rec.Code)
		}
	}
	if okCount != 20 || blockedCount != 5 {
		t.Fatalf("burst counts got ok=%d blocked=%d, want 20/5", okCount, blockedCount)
	}

	// Dead Redis -> must fail open (200)
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:63999", DialTimeout: 50 * time.Millisecond})
	defer func() { _ = dead.Close() }()
	openLim := ratelimit.NewLimiter(dead, logger)
	openMW := openLim.Middleware(20, 20, func(*http.Request) string { return "down" })(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	openMW.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/wallets", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected fail-open 200 on redis error, got %d", rec.Code)
	}
}
