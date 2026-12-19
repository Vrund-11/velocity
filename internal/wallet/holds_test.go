package wallet_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/testkit"
	"github.com/vrundupadhyay/payments/internal/wallet"
)

func TestHoldCaptureAndFrozenCompensationRelease(t *testing.T) {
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

	store := wallet.NewPGStore(pool)
	svc := wallet.NewService(store)

	aliceW, err := svc.CreateWallet(ctx, uuid.New(), "HoldAlice", "USD")
	if err != nil {
		t.Fatal(err)
	}
	bobW, err := svc.CreateWallet(ctx, uuid.New(), "HoldBob", "USD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Deposit(ctx, aliceW.ID, 5000, "hold-seed-"+aliceW.ID.String(), "Seed"); err != nil {
		t.Fatal(err)
	}

	// 1. Hold -> idempotent replay
	hID := uuid.New()
	hr, err := store.HoldFunds(ctx, hID, aliceW.ID, 2000, "USD")
	if err != nil || hr.Status != "held" {
		t.Fatalf("hold failed: hr=%+v err=%v", hr, err)
	}
	hr2, err := store.HoldFunds(ctx, hID, aliceW.ID, 2000, "USD")
	if err != nil || hr2.Status != "held" {
		t.Fatalf("idempotent hold replay failed: hr=%+v err=%v", hr2, err)
	}
	balA, _ := svc.GetBalance(ctx, aliceW.ID)
	if balA.Balance != 3000 {
		t.Fatalf("alice balance after hold = %d, want 3000", balA.Balance)
	}

	// Verify holds system balance == -SUM(open holds) atomically in one snapshot
	var holdsSysBal, openHoldsSum int64
	if err := pool.QueryRow(ctx, `
		SELECT
			(SELECT ab.balance FROM account_balances ab
			 JOIN accounts a ON a.id = ab.account_id
			 WHERE a.name = 'holds' AND a.currency = 'USD' AND a.kind = 'system'),
			(SELECT COALESCE(SUM(amount),0)::bigint FROM holds WHERE status='held' AND currency='USD')
	`).Scan(&holdsSysBal, &openHoldsSum); err != nil {
		t.Fatal(err)
	}
	if -holdsSysBal != openHoldsSum {
		t.Fatalf("holds invariant mismatch: -holdsBal=%d openHoldsSum=%d", -holdsSysBal, openHoldsSum)
	}

	// 2. Capture -> idempotent replay
	capRes, err := store.CaptureHold(ctx, hID, bobW.ID)
	if err != nil || capRes.Status != "captured" {
		t.Fatalf("capture failed: %+v err=%v", capRes, err)
	}
	balB, _ := svc.GetBalance(ctx, bobW.ID)
	if balB.Balance != 2000 {
		t.Fatalf("bob balance = %d, want 2000", balB.Balance)
	}

	// 3. Frozen destination triggers capture refusal, then release restores Alice's funds
	if _, err := pool.Exec(ctx, `UPDATE accounts SET frozen = true WHERE id = $1`, bobW.ID); err != nil {
		t.Fatal(err)
	}
	h2ID := uuid.New()
	if _, err := store.HoldFunds(ctx, h2ID, aliceW.ID, 1500, "USD"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CaptureHold(ctx, h2ID, bobW.ID); err == nil {
		t.Fatal("expected CaptureHold on frozen destination to fail")
	}
	relRes, err := store.ReleaseHold(ctx, h2ID)
	if err != nil || relRes.Status != "released" {
		t.Fatalf("release failed: %+v err=%v", relRes, err)
	}
	balA, _ = svc.GetBalance(ctx, aliceW.ID)
	if balA.Balance != 3000 {
		t.Fatalf("alice balance after release = %d, want 3000", balA.Balance)
	}
}
