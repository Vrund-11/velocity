package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/wallet"
)

type testUser struct {
	UserID    uuid.UUID
	WalletID  uuid.UUID
	Token     string
	Deposited int64
}

type sentRecord struct {
	TransferID uuid.UUID
	FromIdx    int
	ToIdx      int
	Amount     int64
	IdemKey    string
}

func main() {
	gatewayURL := flag.String("gateway", "http://localhost:8080", "gateway base URL")
	walletDSN := flag.String("wallet-dsn", "postgres://payments:payments@localhost:5433/wallet?sslmode=disable", "wallet DB DSN")
	transferDSN := flag.String("transfer-dsn", "postgres://payments:payments@localhost:5433/transfer?sslmode=disable", "transfer DB DSN")
	faultsScript := flag.String("faults", "", "optional fault injection script to run concurrently")
	duration := flag.Duration("duration", 20*time.Second, "traffic duration when no -faults script runs")
	workers := flag.Int("workers", 8, "concurrent transfer workers")
	flag.Parse()

	ctx := context.Background()
	client := &http.Client{Timeout: 8 * time.Second}
	runID := time.Now().UnixMilli()

	// 1. Provision 6 funded test users
	const numUsers = 6
	const seedAmount int64 = 100000
	users := make([]testUser, numUsers)
	for i := range numUsers {
		email := fmt.Sprintf("chaos-%d-%d@example.com", runID, i)
		tok, uid := mustAuth(client, *gatewayURL, email)
		wid := mustCreateWallet(client, *gatewayURL, tok, fmt.Sprintf("chaos-%d", i))
		mustDeposit(client, *gatewayURL, tok, wid, seedAmount, fmt.Sprintf("chaos-dep-%d-%d", runID, i))
		users[i] = testUser{UserID: uid, WalletID: wid, Token: tok, Deposited: seedAmount}
	}
	fmt.Printf("[chaos] provisioned %d funded users (seed=%d each)\n", numUsers, seedAmount)

	var (
		mu       sync.Mutex
		accepted []sentRecord
		attempts atomic.Int64
		stopLoad atomic.Bool
	)

	var wg sync.WaitGroup
	for w := range *workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			seq := 0
			for !stopLoad.Load() {
				seq++
				fromIdx := (workerID + seq) % numUsers
				toIdx := (fromIdx + 1) % numUsers
				idemKey := fmt.Sprintf("chaos-%d-w%d-s%d", runID, workerID, seq)
				amt := int64(50 + (seq % 100))
				attempts.Add(1)

				tid, ok := tryTransfer(client, *gatewayURL, users[fromIdx].Token, users[fromIdx].WalletID, users[toIdx].WalletID, amt, idemKey)
				if ok {
					mu.Lock()
					accepted = append(accepted, sentRecord{
						TransferID: tid,
						FromIdx:    fromIdx,
						ToIdx:      toIdx,
						Amount:     amt,
						IdemKey:    idemKey,
					})
					mu.Unlock()
				}
				time.Sleep(150 * time.Millisecond)
			}
		}(w)
	}

	if *faultsScript != "" {
		fmt.Printf("[chaos] running fault schedule: %s\n", *faultsScript)
		cmd := exec.Command("bash", *faultsScript)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			stopLoad.Store(true)
			wg.Wait()
			fatalf("fault script failed: %v", err)
		}
	} else {
		time.Sleep(*duration)
	}

	stopLoad.Store(true)
	wg.Wait()
	fmt.Printf("[chaos] load stopped: attempts=%d accepted=%d; waiting up to 35s for saga/outbox convergence...\n", attempts.Load(), len(accepted))

	if len(accepted) == 0 {
		fatalf("no accepted transfers recorded during chaos run")
	}

	wPool, err := postgres.NewPool(ctx, *walletDSN, 10)
	if err != nil {
		fatalf("connect wallet postgres: %v", err)
	}
	defer wPool.Close()

	tPool, err := postgres.NewPool(ctx, *transferDSN, 10)
	if err != nil {
		fatalf("connect transfer postgres: %v", err)
	}
	defer tPool.Close()

	// Wait for inflight sagas & outbox rows to converge after recovery
	deadline := time.Now().Add(35 * time.Second)
	for time.Now().Before(deadline) {
		var inflight, wOutbox, tOutbox int
		_ = tPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM transfers WHERE state IN ('pending','funds_held','compensating')`).Scan(&inflight)
		_ = tPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM outbox WHERE published_at IS NULL`).Scan(&tOutbox)
		_ = wPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM outbox WHERE published_at IS NULL`).Scan(&wOutbox)
		if inflight == 0 && tOutbox == 0 && wOutbox == 0 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}

	if err := verifySixMoneyPromises(ctx, wPool, tPool, users, accepted); err != nil {
		fatalf("CHAOS VERIFICATION FAILED: %v", err)
	}
	fmt.Println("[chaos] ALL 6 MONEY PROMISES VERIFIED GREEN!")
}

func verifySixMoneyPromises(ctx context.Context, wPool, tPool *pgxpool.Pool, users []testUser, accepted []sentRecord) error {
	// Promise 1: Exact 1 transfer row per accepted Idempotency-Key
	seen := map[string]bool{}
	for _, rec := range accepted {
		if seen[rec.IdemKey] {
			continue
		}
		seen[rec.IdemKey] = true
		var cnt int
		if err := tPool.QueryRow(ctx,
			`SELECT COUNT(*)::int FROM transfers WHERE user_id = $1 AND idempotency_key = $2`,
			users[rec.FromIdx].UserID, rec.IdemKey,
		).Scan(&cnt); err != nil || cnt != 1 {
			return fmt.Errorf("promise 1 (idempotency %s): count=%d err=%v", rec.IdemKey, cnt, err)
		}
	}
	fmt.Printf("  [1/6] Verified 1:1 persistence across %d unique accepted Idempotency-Keys\n", len(seen))

	// Promise 2: Zero sagas stuck in transient states
	var stuck int
	if err := tPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM transfers WHERE state IN ('pending','funds_held','compensating')`).Scan(&stuck); err != nil {
		return fmt.Errorf("promise 2 query: %w", err)
	}
	if stuck != 0 {
		return fmt.Errorf("promise 2 failed: %d sagas stuck in transient state", stuck)
	}
	fmt.Println("  [2/6] Verified 0 sagas stuck in pending/funds_held/compensating")

	// Promise 3: -holds_balance == SUM(open held + in_review holds)
	if err := postgres.CheckBooks(ctx, wPool); err != nil {
		return fmt.Errorf("promise 3 failed (checkBooks): %w", err)
	}
	fmt.Println("  [3/6] Verified -holds_balance == SUM(open holds) & double-entry zero-sum")

	// Promise 4: Exact cent wallet balances match settled completed transfers
	walletIdxByID := map[uuid.UUID]int{}
	expectedBal := make([]int64, len(users))
	walletIDs := make([]uuid.UUID, len(users))
	for i, u := range users {
		walletIdxByID[u.WalletID] = i
		expectedBal[i] = u.Deposited
		walletIDs[i] = u.WalletID
	}
	rows, err := tPool.Query(ctx, `
		SELECT from_wallet_id, to_wallet_id, amount
		FROM transfers
		WHERE state = 'completed' AND from_wallet_id = ANY($1)`, walletIDs)
	if err != nil {
		return fmt.Errorf("promise 4 transfers query: %w", err)
	}
	for rows.Next() {
		var fromW, toW uuid.UUID
		var amt int64
		if err := rows.Scan(&fromW, &toW, &amt); err != nil {
			rows.Close()
			return err
		}
		if fi, ok := walletIdxByID[fromW]; ok {
			expectedBal[fi] -= amt
		}
		if ti, ok := walletIdxByID[toW]; ok {
			expectedBal[ti] += amt
		}
	}
	rows.Close()
	for i, u := range users {
		var actualBal int64
		if err := wPool.QueryRow(ctx, `SELECT balance FROM account_balances WHERE account_id = $1`, u.WalletID).Scan(&actualBal); err != nil {
			return fmt.Errorf("promise 4 balance query (%s): %w", u.WalletID, err)
		}
		if actualBal != expectedBal[i] {
			return fmt.Errorf("promise 4 failed on wallet %s: actual=%d expected=%d", u.WalletID, actualBal, expectedBal[i])
		}
	}
	fmt.Printf("  [4/6] Verified exact cent balances across all %d test wallets\n", len(users))

	// Promise 5: Outboxes drained in both wallet & transfer DBs
	var wPending, tPending int
	if err := wPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM outbox WHERE published_at IS NULL`).Scan(&wPending); err != nil {
		return err
	}
	if err := tPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM outbox WHERE published_at IS NULL`).Scan(&tPending); err != nil {
		return err
	}
	if wPending != 0 || tPending != 0 {
		return fmt.Errorf("promise 5 failed: pending outbox wallet=%d transfer=%d", wPending, tPending)
	}
	fmt.Println("  [5/6] Verified wallet & transfer outboxes drained (0 pending)")

	// Promise 6: Reconciliation reports 0 discrepancies
	disc, err := wallet.Reconcile(ctx, wPool)
	if err != nil || disc != 0 {
		return fmt.Errorf("promise 6 failed: discrepancies=%d err=%v", disc, err)
	}
	fmt.Println("  [6/6] Verified wallet reconciliation reports 0 discrepancies")
	return nil
}

func mustAuth(client *http.Client, base, email string) (string, uuid.UUID) {
	b, _ := json.Marshal(map[string]string{"email": email, "password": "Password123!"})
	resp, err := client.Post(base+"/v1/auth/register", "application/json", bytes.NewReader(b))
	if err != nil || resp.StatusCode != 201 {
		fatalf("signup %s failed: err=%v resp=%v", email, err, resp)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		AccessToken string `json:"access_token"`
		User        struct {
			ID uuid.UUID `json:"id"`
		} `json:"user"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.AccessToken, out.User.ID
}

func mustCreateWallet(client *http.Client, base, token, name string) uuid.UUID {
	b, _ := json.Marshal(map[string]string{"name": name, "currency": "USD"})
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/wallets", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != 201 {
		fatalf("create wallet failed: err=%v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.ID
}

func mustDeposit(client *http.Client, base, token string, walletID uuid.UUID, amt int64, ref string) {
	b, _ := json.Marshal(map[string]any{"amount": amt, "reference_id": ref, "description": "chaos seed"})
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/wallets/"+walletID.String()+"/deposits", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", ref)
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != 201 {
		fatalf("deposit failed: err=%v", err)
	}
	_ = resp.Body.Close()
}

func tryTransfer(client *http.Client, base, token string, fromW, toW uuid.UUID, amt int64, idemKey string) (uuid.UUID, bool) {
	b, _ := json.Marshal(map[string]any{
		"from_wallet_id": fromW.String(),
		"to_wallet_id":   toW.String(),
		"amount":         amt,
		"description":    "chaos transfer",
	})
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/transfers", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", idemKey)
	resp, err := client.Do(req)
	if err != nil {
		return uuid.Nil, false
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusAccepted {
		return uuid.Nil, false
	}
	var out struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.ID, out.ID != uuid.Nil
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
