package wallet_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/testkit"
	"github.com/vrundupadhyay/payments/internal/wallet"
)

func TestFXConvertReconcileAndFormulaSafeCSV(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, testDSN(), 10)
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	t.Cleanup(pool.Close)
	testkit.RegisterCheckBooks(t, pool)

	pgStore := wallet.NewPGStore(pool)
	svc := wallet.NewService(pgStore)
	userID := uuid.New()

	usdW, err := svc.CreateWallet(ctx, userID, "=CMD('calc')", "USD")
	if err != nil {
		t.Fatal(err)
	}
	usdW2, err := svc.CreateWallet(ctx, uuid.New(), "NormalWallet", "USD")
	if err != nil {
		t.Fatal(err)
	}
	eurW, err := svc.CreateWallet(ctx, userID, "EURVault", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Deposit(ctx, usdW.ID, 1000, "fx-seed-"+usdW.ID.String(), "Seed"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Transfer(ctx, usdW.ID, usdW2.ID, 100, "@SUM(1,1)"); err != nil {
		t.Fatal(err)
	}

	// 1. FX Quote & Convert 333 USD cents -> EUR (0.92, 50 bps fee => fee=2, net=331, payout=304)
	quote, err := pgStore.CreateFXQuote(ctx, userID, "USD", "EUR", 333)
	if err != nil {
		t.Fatalf("CreateFXQuote: %v", err)
	}
	if quote.FeeAmount != 2 || quote.TargetAmount != 304 {
		t.Fatalf("unexpected quote calc: %+v", quote)
	}

	conv, err := pgStore.ConvertFX(ctx, userID, quote.QuoteID, usdW.ID, eurW.ID, 333)
	if err != nil {
		t.Fatalf("ConvertFX: %v", err)
	}
	if conv.FeeAmount != 2 || conv.TargetAmount != 304 {
		t.Fatalf("unexpected convert result: %+v", conv)
	}

	balUSD, _ := svc.GetBalance(ctx, usdW.ID)
	balEUR, _ := svc.GetBalance(ctx, eurW.ID)
	if balUSD.Balance != 567 || balEUR.Balance != 304 {
		t.Fatalf("balances USD=%d EUR=%d, want 567 and 304", balUSD.Balance, balEUR.Balance)
	}

	// Quote replay returns 409 conflict
	if _, err := pgStore.ConvertFX(ctx, userID, quote.QuoteID, usdW.ID, eurW.ID, 333); err == nil {
		t.Fatal("expected quote reuse error")
	} else if ae, ok := apperr.As(err); !ok || ae.Status != 409 {
		t.Fatalf("expected 409 quote_used, got %v", err)
	}

	// 2. Leader-elected reconciliation runs slot once and rejects duplicate slot
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	slot := time.Now().UTC().Truncate(time.Second)
	ran1, disc, err := wallet.RunReconcileSlot(ctx, pool, slot, logger)
	if err != nil || !ran1 || disc != 0 {
		t.Fatalf("reconcile1 ran=%v disc=%d err=%v", ran1, disc, err)
	}
	ran2, _, err := wallet.RunReconcileSlot(ctx, pool, slot, logger)
	if err != nil || ran2 {
		t.Fatalf("reconcile2 should skip duplicate slot: ran=%v err=%v", ran2, err)
	}

	// 3. CSV streaming escapes formula characters
	mux := http.NewServeMux()
	wallet.NewHandler(svc, logger).Register(mux)
	req := httptest.NewRequest(http.MethodGet, "/v1/wallets/"+usdW.ID.String()+"/statement", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("statement status=%d body=%s", rec.Code, rec.Body.String())
	}
	csvBody := rec.Body.String()
	if !strings.Contains(csvBody, "'=CMD('calc')") || !strings.Contains(csvBody, "'@SUM(1,1)") {
		t.Fatalf("expected CSV formula escaping in:\n%s", csvBody)
	}
}
