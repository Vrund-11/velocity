package webhook_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/platform/events"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/webhook"
	"github.com/vrundupadhyay/payments/internal/webhook/webhookdb"
)

func TestSSRFMultiVectorBlocksAndStandardHMAC(t *testing.T) {
	// 1. URL validation checks
	for _, bad := range []string{
		"http://169.254.169.254/latest/meta-data",
		"https://127.0.0.1:8081/healthz",
		"https://10.0.0.1/internal",
		"https://[::1]/internal",
		"https://100.64.0.1/cgnat",
		"https://user:pass@example.com/hook",
		"ftp://example.com/hook",
	} {
		if err := webhook.ValidateTargetURL(bad, false); err == nil {
			t.Fatalf("expected ValidateTargetURL to block %q", bad)
		}
	}
	if err := webhook.ValidateTargetURL("http://hooks.example.com/cb", true); err == nil {
		t.Fatal("expected prod HTTPS requirement to reject http://")
	}

	// 2. Dial-time net.Dialer.Control blocks loopback even when resolved dynamically (e.g., localhost/DNS rebind)
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer localSrv.Close()

	// Replace 127.0.0.1 with localhost so ValidateTargetURL allows URL syntax, forcing net.Dialer.Control to catch resolved loopback IP.
	rebindURL := strings.Replace(localSrv.URL, "127.0.0.1", "localhost", 1)
	client := webhook.NewSSRFSafeClient(false)
	resp, err := client.Get(rebindURL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatalf("expected SSRF client Dialer.Control to block dial to localhost (%s)", rebindURL)
	}
	if !strings.Contains(err.Error(), "restricted IP") {
		t.Fatalf("unexpected SSRF error message: %v", err)
	}

	// 3. Standard Webhooks HMAC signing & verification + replay tolerance
	secret := "whsec_testsecret"
	msgID := uuid.NewString()
	now := time.Now().UTC()
	body := []byte(`{"id":"1"}`)
	sig := webhook.Sign(secret, msgID, now.Unix(), body)
	if err := webhook.Verify(secret, msgID, strconvInt(now.Unix()), sig, body, now); err != nil {
		t.Fatalf("valid HMAC verify failed: %v", err)
	}
	if err := webhook.Verify(secret, msgID, strconvInt(now.Add(-10*time.Minute).Unix()), sig, body, now); err == nil {
		t.Fatal("expected stale timestamp to fail verification")
	}
	if err := webhook.Verify(secret, msgID, strconvInt(now.Unix()), sig, []byte(`{"id":"2"}`), now); err == nil {
		t.Fatal("expected tampered body to fail verification")
	}
}

func strconvInt(v int64) string {
	return strconv.FormatInt(v, 10)
}

func TestWebhookEnqueueAndDeliverStore(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping webhook DB test under -short")
	}
	ctx := context.Background()
	dsn := os.Getenv("TEST_WEBHOOK_DB_DSN")
	if dsn == "" {
		dsn = "postgres://payments:payments@localhost:5433/webhook?sslmode=disable"
	}
	pool, err := postgres.NewPool(ctx, dsn, 10)
	if err != nil {
		t.Skipf("webhook db unavailable: %v", err)
	}
	defer pool.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := webhook.NewWorker(pool, nil, false, logger)
	q := webhookdb.New(pool)

	userID := uuid.New()
	ep, err := q.CreateWebhookEndpoint(ctx, webhookdb.CreateWebhookEndpointParams{
		ID:     uuid.New(),
		UserID: userID,
		Url:    "https://hooks.example.com/events",
		Secret: "whsec_unit",
		Events: []string{events.SubjectDepositCompleted},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, raw, _ := events.NewEnvelope(events.SubjectDepositCompleted, uuid.New(), events.DepositCompletedData{
		TransactionID: uuid.New(),
		WalletID:      uuid.New(),
		UserID:        userID,
		Amount:        500,
		Currency:      "USD",
		ReferenceID:   "wh-ref",
		Balance:       500,
	})
	if err := w.EnqueueFromEvent(ctx, raw); err != nil {
		t.Fatal(err)
	}
	// Duplicate enqueue is idempotent via UNIQUE(endpoint_id, event_id)
	if err := w.EnqueueFromEvent(ctx, raw); err != nil {
		t.Fatal(err)
	}

	list, err := q.ListDeliveriesByEndpoint(ctx, webhookdb.ListDeliveriesByEndpointParams{
		EndpointID: ep.ID, UserID: userID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Status != "pending" {
		t.Fatalf("expected 1 pending delivery, got %+v", list)
	}
}
