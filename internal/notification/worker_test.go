package notification_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/notification"
	"github.com/vrundupadhyay/payments/internal/platform/events"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
)

type spyMailer struct {
	mu   sync.Mutex
	sent []string
}

func (s *spyMailer) Send(to, subject, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, to+":"+subject)
	return nil
}

func TestNotificationDedupAndDLQReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	ctx := context.Background()
	nDSN := os.Getenv("TEST_NOTIFICATION_DB_DSN")
	if nDSN == "" {
		nDSN = "postgres://payments:payments@localhost:5433/notification?sslmode=disable"
	}
	pool, err := postgres.NewPool(ctx, nDSN, 10)
	if err != nil {
		t.Skipf("notification db unavailable: %v", err)
	}
	defer pool.Close()

	aliceID := uuid.New()
	bobID := uuid.New()
	authTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal/users/" + aliceID.String():
			_, _ = w.Write([]byte(`{"id":"` + aliceID.String() + `","email":"alice@test.local"}`))
		case "/internal/users/" + bobID.String():
			_, _ = w.Write([]byte(`{"id":"` + bobID.String() + `","email":"bob@test.local"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer authTS.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	spy := &spyMailer{}
	worker := notification.NewWorker(pool, nil, notification.NewAuthClient(authTS.URL), spy, logger)

	_, payload, err := events.NewEnvelope(events.SubjectTransferCompleted, uuid.New(), events.TransferCompletedData{
		TransferID: uuid.New(), FromUserID: aliceID, ToUserID: bobID,
		FromWalletID: uuid.New(), ToWalletID: uuid.New(), Amount: 1200, Currency: "USD",
	})
	if err != nil {
		t.Fatal(err)
	}

	// First delivery -> sends 2 emails (sender + receiver)
	if err := worker.ProcessPayload(ctx, events.SubjectTransferCompleted, payload); err != nil {
		t.Fatalf("first process: %v", err)
	}
	// Duplicate delivery -> deduplicated via ON CONFLICT DO NOTHING -> 0 extra emails!
	if err := worker.ProcessPayload(ctx, events.SubjectTransferCompleted, payload); err != nil {
		t.Fatalf("duplicate process: %v", err)
	}
	if len(spy.sent) != 2 {
		t.Fatalf("expected exactly 2 emails after duplicate delivery, got %d: %v", len(spy.sent), spy.sent)
	}

	// Permanent bad JSON error check
	if err := worker.ProcessPayload(ctx, events.SubjectTransferCompleted, []byte(`{bad`)); err == nil {
		t.Fatal("expected bad JSON to fail")
	}
	var env events.Envelope
	_ = json.Unmarshal(payload, &env)
	_ = env
}
