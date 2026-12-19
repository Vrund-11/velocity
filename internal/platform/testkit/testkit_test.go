package testkit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/platform/testkit"
	"github.com/vrundupadhyay/payments/internal/wallet"
)

func TestTestcontainersMigrationsAndCheckBooksCatchesMismatch(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping container integration test under -short")
	}
	ctx := context.Background()
	pgEnv, err := testkit.StartPostgres(ctx, "wallet")
	if err != nil {
		t.Fatalf("StartPostgres: %v", err)
	}
	defer pgEnv.Close()

	svc := wallet.NewService(wallet.NewPGStore(pgEnv.Pool))
	w, err := svc.CreateWallet(ctx, uuid.New(), "AuditWallet", "USD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Deposit(ctx, w.ID, 5000, "tk-dep-"+uuid.NewString(), "Seed"); err != nil {
		t.Fatal(err)
	}

	// Clean books must pass
	if err := testkit.CheckBooks(ctx, pgEnv.Pool); err != nil {
		t.Fatalf("expected balanced books, got: %v", err)
	}

	// Break-It Lab #1: inject an unbalanced open hold row (without ledger hold movement) -> CheckBooks must fail loudly.
	if _, err := pgEnv.Pool.Exec(ctx, `
		INSERT INTO holds (id, wallet_id, amount, currency, status)
		VALUES ($1, $2, 1234, 'USD', 'held')`, uuid.New(), w.ID); err != nil {
		t.Fatal(err)
	}
	err = testkit.CheckBooks(ctx, pgEnv.Pool)
	if err == nil || !strings.Contains(err.Error(), "holds invariant mismatch") {
		t.Fatalf("expected holds invariant mismatch error, got: %v", err)
	}
}
