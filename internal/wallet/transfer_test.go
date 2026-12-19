package wallet_test

import (
	"context"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/testkit"
	"github.com/vrundupadhyay/payments/internal/wallet"
)

func testDSN() string {
	if v := os.Getenv("TEST_WALLET_DB_DSN"); v != "" {
		return v
	}
	return "postgres://payments:payments@localhost:5433/wallet?sslmode=disable"
}

func TestConcurrentTransfersAndInvariant(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, testDSN(), 20)
	if err != nil {
		t.Skipf("postgres unavailable for concurrency test: %v", err)
	}
	t.Cleanup(pool.Close)
	testkit.RegisterCheckBooks(t, pool)

	svc := wallet.NewService(wallet.NewPGStore(pool))

	const numWallets = 4
	const initialCents int64 = 10000 // $100.00 each
	wallets := make([]wallet.Wallet, numWallets)
	for i := range numWallets {
		w, err := svc.CreateWallet(ctx, uuid.New(), "ConcTest", "USD")
		if err != nil {
			t.Fatalf("create wallet %d: %v", i, err)
		}
		if _, err := svc.Deposit(ctx, w.ID, initialCents, "seed-"+w.ID.String(), "Seed"); err != nil {
			t.Fatalf("seed wallet %d: %v", i, err)
		}
		wallets[i] = w
	}

	const goroutines = 200
	var wg sync.WaitGroup
	var succeeded atomic.Int64
	var errCount atomic.Int64

	for g := range goroutines {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			fromIdx := idx % numWallets
			toIdx := (idx + 1 + rand.IntN(numWallets-1)) % numWallets
			amt := int64(500 + rand.IntN(25)*100) // $5..$29
			_, err := svc.Transfer(ctx, wallets[fromIdx].ID, wallets[toIdx].ID, amt, "conc")
			if err != nil {
				if err != wallet.ErrInsufficientFunds {
					t.Errorf("unexpected non-balance error (deadlock/db err?): %v", err)
					errCount.Add(1)
				}
				return
			}
			succeeded.Add(1)
		}(g)
	}
	wg.Wait()

	if errCount.Load() != 0 {
		t.Fatalf("got %d unexpected errors under concurrency", errCount.Load())
	}
	if succeeded.Load() == 0 {
		t.Fatal("expected at least some concurrent transfers to succeed")
	}

	// Assert per-wallet >= 0 and total sum conserved
	var sumWallets int64
	for i, w := range wallets {
		b, err := svc.GetBalance(ctx, w.ID)
		if err != nil {
			t.Fatalf("get balance %d: %v", i, err)
		}
		if b.Balance < 0 {
			t.Fatalf("OVERDRAW detected on wallet %d: balance=%d", i, b.Balance)
		}
		sumWallets += b.Balance
	}
	wantSum := int64(numWallets) * initialCents
	if sumWallets != wantSum {
		t.Fatalf("money conservation violated: got=%d want=%d", sumWallets, wantSum)
	}

	var totalDebits, totalCredits int64
	if err := pool.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN direction = 'debit' THEN amount ELSE 0 END), 0)::bigint,
			COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount ELSE 0 END), 0)::bigint
		FROM entries
		WHERE currency = 'USD'`).Scan(&totalDebits, &totalCredits); err != nil {
		t.Fatalf("ledger invariant query: %v", err)
	}
	if totalDebits != totalCredits {
		t.Fatalf("books out of balance! debits=%d credits=%d", totalDebits, totalCredits)
	}
	t.Logf("200 concurrent transfers finished: %d succeeded, total=%d exact, global debits=credits=%d, 0 overdraws, 0 deadlocks", succeeded.Load(), sumWallets, totalDebits)
}
