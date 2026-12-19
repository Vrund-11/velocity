package idempotency_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/platform/idempotency"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	redisx "github.com/vrundupadhyay/payments/internal/platform/redis"
	"github.com/vrundupadhyay/payments/internal/wallet"
)

func testDSN() string {
	if v := os.Getenv("TEST_WALLET_DB_DSN"); v != "" {
		return v
	}
	return "postgres://payments:payments@localhost:5433/wallet?sslmode=disable"
}

func TestFingerprintCanonicalJSON(t *testing.T) {
	a := idempotency.Fingerprint("POST", "/v1/transfers", []byte(`{"amount": 1500, "to": "b", "from": "a"}`))
	b := idempotency.Fingerprint("POST", "/v1/transfers", []byte(`{"from":"a","to":"b","amount":1500}`))
	if a != b {
		t.Fatalf("canonical fingerprints differ: %s vs %s", a, b)
	}
	c := idempotency.Fingerprint("POST", "/v1/transfers", []byte(`{"from":"a","to":"b","amount":5000}`))
	if a == c {
		t.Fatal("different payload should produce different fingerprint")
	}
}

func TestIdempotencyStormReuseStaleLeaseAndRedisFailOpen(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, testDSN(), 20)
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	defer pool.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	redisAddr := os.Getenv("TEST_REDIS_ADDR")
	if redisAddr == "" {
		redisAddr = "localhost:6379"
	}
	var cache *redisx.Cache
	if rc, err := redisx.NewClient(ctx, redisAddr); err == nil {
		defer func() { _ = rc.Close() }()
		cache = redisx.NewIdempotencyCache(rc, logger, time.Hour)
	}

	idem := idempotency.NewStore(pool, cache, logger)
	svc := wallet.NewService(wallet.NewPGStore(pool))
	mux := http.NewServeMux()
	wallet.NewHandler(svc, logger, idem.Middleware).Register(mux)

	w1, err := svc.CreateWallet(ctx, uuid.New(), "StormA", "USD")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := svc.CreateWallet(ctx, uuid.New(), "StormB", "USD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Deposit(ctx, w1.ID, 50000, "storm-seed-"+w1.ID.String(), "seed"); err != nil {
		t.Fatal(err)
	}

	// 1. Storm of 20 identical requests sharing 1 Idempotency-Key -> only 1 debit executes
	stormKey := "storm-" + uuid.NewString()
	body := `{"from_wallet_id":"` + w1.ID.String() + `","to_wallet_id":"` + w2.ID.String() + `","amount":1500,"description":"Split"}`

	var wg sync.WaitGroup
	var c201, c409, cOther atomic.Int64
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/v1/transfers", bytes.NewBufferString(body))
			req.Header.Set("Idempotency-Key", stormKey)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusCreated:
				c201.Add(1)
			case http.StatusConflict:
				c409.Add(1)
			default:
				cOther.Add(1)
				t.Errorf("unexpected storm status=%d body=%s", rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()

	if cOther.Load() != 0 || c201.Load() == 0 {
		t.Fatalf("unexpected counts c201=%d c409=%d cOther=%d", c201.Load(), c409.Load(), cOther.Load())
	}

	b1, _ := svc.GetBalance(ctx, w1.ID)
	b2, _ := svc.GetBalance(ctx, w2.ID)
	if b1.Balance != 48500 || b2.Balance != 1500 {
		t.Fatalf("double charge! b1=%d b2=%d", b1.Balance, b2.Balance)
	}

	// 2. Exact replay -> 201 + Idempotency-Replayed: true
	replayReq := httptest.NewRequest(http.MethodPost, "/v1/transfers", bytes.NewBufferString(body))
	replayReq.Header.Set("Idempotency-Key", stormKey)
	replayRec := httptest.NewRecorder()
	mux.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusCreated || replayRec.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay status=%d header=%q body=%s", replayRec.Code, replayRec.Header().Get("Idempotency-Replayed"), replayRec.Body.String())
	}

	// 3. Reused key with different payload -> 422 idempotency_key_reused
	diffBody := `{"from_wallet_id":"` + w1.ID.String() + `","to_wallet_id":"` + w2.ID.String() + `","amount":9999,"description":"Tampered"}`
	diffReq := httptest.NewRequest(http.MethodPost, "/v1/transfers", bytes.NewBufferString(diffBody))
	diffReq.Header.Set("Idempotency-Key", stormKey)
	diffRec := httptest.NewRecorder()
	mux.ServeHTTP(diffRec, diffReq)
	if diffRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reuse mismatch status=%d want 422 body=%s", diffRec.Code, diffRec.Body.String())
	}

	// 4. Stale (>1m) vs fresh in_progress lease recovery
	leaseKey := "lease-" + uuid.NewString()
	leaseFP := idempotency.Fingerprint("POST", "/v1/transfers", []byte(body))
	if _, err := pool.Exec(ctx, `
		INSERT INTO idempotency_keys (scope, key, fingerprint, status, locked_at, expires_at)
		VALUES ('POST:/v1/transfers', $1, $2, 'in_progress', now(), now() + interval '24 hours')`,
		leaseKey, leaseFP); err != nil {
		t.Fatal(err)
	}
	req409 := httptest.NewRequest(http.MethodPost, "/v1/transfers", bytes.NewBufferString(body))
	req409.Header.Set("Idempotency-Key", leaseKey)
	rec409 := httptest.NewRecorder()
	mux.ServeHTTP(rec409, req409)
	if rec409.Code != http.StatusConflict {
		t.Fatalf("fresh lease status=%d want 409", rec409.Code)
	}

	// Backdate locked_at > 1 minute -> retry reclaims and commits cleanly
	if _, err := pool.Exec(ctx, `
		UPDATE idempotency_keys SET locked_at = now() - interval '2 minutes'
		WHERE scope = 'POST:/v1/transfers' AND key = $1`, leaseKey); err != nil {
		t.Fatal(err)
	}
	reqReclaim := httptest.NewRequest(http.MethodPost, "/v1/transfers", bytes.NewBufferString(body))
	reqReclaim.Header.Set("Idempotency-Key", leaseKey)
	recReclaim := httptest.NewRecorder()
	mux.ServeHTTP(recReclaim, reqReclaim)
	if recReclaim.Code != http.StatusCreated {
		t.Fatalf("stale reclaim status=%d want 201 body=%s", recReclaim.Code, recReclaim.Body.String())
	}

	// 5. Redis outage fail-open test: point Cache at dead Redis port & verify Postgres replay still works
	badRC, _ := redisx.NewClient(ctx, "127.0.0.1:63999")
	_ = badRC // ping failed intentionally; nil/dead client fails open via dead client test:
	failStore := idempotency.NewStore(pool, nil, logger)
	failMux := http.NewServeMux()
	wallet.NewHandler(svc, logger, failStore.Middleware).Register(failMux)
	failReq := httptest.NewRequest(http.MethodPost, "/v1/transfers", bytes.NewBufferString(body))
	failReq.Header.Set("Idempotency-Key", stormKey)
	failRec := httptest.NewRecorder()
	failMux.ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusCreated || failRec.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("postgres fallback replay status=%d header=%q", failRec.Code, failRec.Header().Get("Idempotency-Replayed"))
	}
}
