# Step 4: Safe Transfers (Row Locks, Deadlock Prevention & Idempotency) (Ep 6–7)

**Companions:** [Step 4 Q&As](../interactives/interview/step-04-concurrency-and-idempotency.md) · [Step 4 Position](../interactives/position/step-04-concurrency-and-idempotency.md) · [Current Position](../interactives/position/README.md)

## Goal
Make wallet-to-wallet transfers safe against double-spending, concurrent overdraws, and deadlocks, and add Postgres + Redis idempotency keys so network retries never double-charge.

## Mental Model (Plain English)
- **Why naive transfers overdraw:** Checking `balance >= amount` in Go and then inserting debit/credit rows lets two concurrent requests both read `$100`, both pass the check, and overdraw the wallet to `-$100`.
- **Why `Read Committed` + row locking (`FOR UPDATE`):** Under `Repeatable Read`, a transaction waiting on a row lock still sees the *old* snapshot taken before waiting—so it reads a stale pre-transfer balance and still overdraws. Under `Read Committed`, Postgres takes a fresh statement snapshot *after* acquiring `SELECT ... FOR UPDATE`, guaranteeing it sees the newly committed balance.
- **Why UUID sort lock ordering:** If request 1 locks `Alice` then waits for `Bob` while request 2 locks `Bob` then waits for `Alice`, both stall in a circular wait (`40P01` deadlock). Sorting `[fromID, toID]` by raw bytes (`bytes.Compare`) makes every concurrent transfer acquire locks in identical order.
- **Why atomic idempotency:** Saving an idempotency record *after* committing money creates a crash window where a retry double-charges. Completing the `idempotency_keys` row inside the **same Postgres transaction** as the debit/credit entries makes completion and money movement all-or-nothing.

## Build Spec for Antigravity

### 1. Safe Transfers (`internal/wallet/transfer.go` & `postgres/retry.go`)
- Define `ErrInsufficientFunds` via `apperr.RuleError` (`422`, code `insufficient_funds`).
- Inside `InTx` with explicit `pgx.TxOptions{IsoLevel: pgx.ReadCommitted}`:
  1. Reject self-transfers (`from == to`) and invalid/non-positive amounts (`422`).
  2. Sort `[fromID, toID]` by `bytes.Compare`; lock **both** account rows in canonical order (`SELECT id, owner_id, currency, kind FROM accounts WHERE id = $1 FOR UPDATE`). Confirm both have `kind = 'wallet'` (`404` otherwise) and matching `currency` (`422` on mismatch).
  3. Read sender balance from `account_balances` **after** lock acquisition; return `ErrInsufficientFunds` if `balance < amount`.
  4. Insert transaction + debit sender + credit receiver.
- Add `internal/platform/postgres/retry.go`: retry loop (max 5 attempts, exponential backoff + full jitter) ONLY on transient Postgres SQLSTATE `40001` (serialization failure) and `40P01` (deadlock detected).
- **Temporary HTTP Endpoint on `wallet`** (`internal/wallet/http.go`, moved behind `cmd/transfer` Saga in Step 6):
  - `POST /v1/transfers` → `201 Created`
    - Req: `{"from_wallet_id":"<uuid>","to_wallet_id":"<uuid>","amount":1500,"description":"Split dinner"}`
    - Res: `{"transaction_id":"<uuid>","from_wallet_id":"<uuid>","to_wallet_id":"<uuid>","amount":1500,"currency":"USD","description":"Split dinner","created_at":"..."}`

### 2. Idempotency Keys (`internal/platform/idempotency/` & `internal/platform/redis/`)
- Migration `db/wallet/migrations/000003_idempotency_keys.up.sql` (+ `.down.sql`):
  - `idempotency_keys(scope TEXT NOT NULL, key TEXT NOT NULL, fingerprint TEXT NOT NULL, status TEXT NOT NULL CHECK (status IN ('in_progress','completed')), response_code INT, response_body BYTEA, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), locked_at TIMESTAMPTZ NOT NULL DEFAULT now(), completed_at TIMESTAMPTZ, expires_at TIMESTAMPTZ NOT NULL, PRIMARY KEY (scope, key))`
  - Add index on `expires_at` for periodic/batch cleanup; default TTL = `24h`.
- **Fingerprint:** SHA-256 hex digest of `method + "\n" + path + "\n" + canonicalJSON(body)` (sorted object keys, stripped insignificant whitespace so field order doesn't cause false mismatches).
- **Middleware Wiring (`POST /v1/wallets/{id}/deposits` and `POST /v1/transfers`):**
  - Wrap only mutating deposit and transfer handlers with `idempotency.Middleware` (reads `Idempotency-Key` header; empty/missing header → `400`).
  - `scope` = `"POST:/v1/wallets/{id}/deposits"` / `"POST:/v1/transfers"` (updated in Step 5 to include `user_id` once auth exists).
- **SQL Acquire / Recovery / Cleanup Rules:**
  1. **Expired key cleanup:** Before or inside acquire, purge stale expired rows (`DELETE FROM idempotency_keys WHERE scope = $1 AND key = $2 AND expires_at < now()`), plus an optional background/on-demand sweep `DELETE FROM idempotency_keys WHERE expires_at < now()`.
  2. **Claim or reclaim stale lease (`1m`):** Attempt `INSERT ... VALUES ($1, $2, $3, 'in_progress', now(), now() + interval '24 hours') ON CONFLICT (scope, key) DO UPDATE SET fingerprint = EXCLUDED.fingerprint, status = 'in_progress', locked_at = now(), expires_at = EXCLUDED.expires_at WHERE idempotency_keys.expires_at < now() OR (idempotency_keys.status = 'in_progress' AND idempotency_keys.locked_at < now() - interval '1 minute')`.
  3. If `0` rows returned, `SELECT` the existing row:
     - `fingerprint != incoming` → return `422` (`idempotency_key_reused`).
     - `status == 'in_progress'` (fresh lease `< 1m`) → return `409` (`request_in_progress`).
     - `status == 'completed'` → replay stored `response_code` + `response_body` + header `Idempotency-Replayed: true`.
  4. **Atomic completion:** On handler commit, `UPDATE idempotency_keys SET status = 'completed', response_code = $3, response_body = $4, completed_at = now() WHERE scope = $1 AND key = $2` inside the **same DB transaction** as the ledger entries.
  5. **Error cleanup:** On validation/business failure (`4xx`) or aborted transaction, `DELETE FROM idempotency_keys WHERE scope = $1 AND key = $2 AND status = 'in_progress'` so the caller can fix the payload and retry with the same key; on crash (`5xx`), the `1 minute` lease lets retries reclaim automatically.
- **Redis fast-path (`internal/platform/redis/`):** Cache **completed** `(code, body, fingerprint)` entries (`1h` TTL); check fingerprint match before replaying with `Idempotency-Replayed: true`. If Redis errors or times out, log a warning and fall back to Postgres (**fail open**).

### 3. Concurrency Tests
- `TestConcurrentTransfers`: 200 goroutines firing opposite/random transfers across 4 wallets under `go test -race` — assert total system money invariant holds, zero negative balances, zero deadlocks.
- `TestIdempotencyStorm`: 20 goroutines firing the identical `Idempotency-Key` concurrently — assert exactly 1 ledger transfer executes, while others receive `409` or `Idempotency-Replayed: true`.

## Code-Reading Checkpoints
1. `internal/wallet/transfer.go`: Verify `pgx.ReadCommitted` (not default or `RepeatableRead`), `bytes.Compare` UUID sorting *before* `FOR UPDATE`, and balance read *after* both rows are locked.
2. `internal/platform/idempotency/`: Verify `completed` status is updated inside the **same** `pgx.Tx` as the ledger entries, and verify the `locked_at < now() - interval '1 minute'` stale-lease reclaim condition.
3. `internal/platform/redis/`: Confirm Redis lookup failure logs and delegates to Postgres rather than returning `500`.

## Quick Check
- `go test -race ./internal/wallet/... ./internal/platform/idempotency/...` passes green.
- `POST /v1/transfers` moves money cleanly with `Idempotency-Key`; repeating the exact request returns `Idempotency-Replayed: true` without changing balances.

## Break-It Lab (Try to Break It)
1. **Naive race / `Repeatable Read` overdraft:** In a scratch test, remove `FOR UPDATE` (or switch `IsoLevel` to `pgx.RepeatableRead`) and launch 10 concurrent `$60` transfers out of a `$100` wallet — observe negative/overdrawn balance. Restore `ReadCommitted` + `FOR UPDATE` and verify balance stays `>= 0`.
2. **Deadlock experiment (`40P01`):** Temporarily disable UUID sort ordering in a scratch test and run `A→B` vs `B→A` concurrently — observe Postgres SQLSTATE `40P01` deadlock; re-enable `bytes.Compare` ordering and confirm zero deadlocks under `go test -race`.
3. **Idempotency reuse, in-progress & replay:**
   - Send `Idempotency-Key: k1` for `$10` → `201`. Resend exact `k1` → `201` + `Idempotency-Replayed: true`, balance unchanged.
   - Resend `k1` with `$50` → `422 idempotency_key_reused`.
   - Seed an `in_progress` row with fresh `locked_at = now()` → returns `409 request_in_progress`; backdate `locked_at = now() - interval '2 minutes'` → next retry reclaims and completes cleanly.
4. **Redis outage:** Run `docker compose stop redis` and replay a completed `Idempotency-Key` — verify Postgres still blocks double-charge and returns the stored replay.

## Interview Prep
- **Why `Read Committed` instead of `Repeatable Read` with `SELECT FOR UPDATE`?** `Repeatable Read` takes its snapshot *before* waiting on the row lock, causing stale balance reads and overdraws. `Read Committed` takes a fresh snapshot right after acquiring the lock.
- **Why update `idempotency_keys` in the same DB transaction as the transfer?** Eliminates the crash window between committing money and recording completion so retries never double-charge.
