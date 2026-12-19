# Step 4 Interview Q&As — Concurrency, Row Locks & Idempotency

Back to [Step 4 Spec](../../docs/step-04-concurrency-and-idempotency.md) · [Current Position](../position/README.md) · [Step 4 Position](../position/step-04-concurrency-and-idempotency.md)

---

### Q1. Why must we use `Read Committed` instead of `Repeatable Read` with `SELECT ... FOR UPDATE`?
**Short Answer:** `Repeatable Read` reads stale pre-lock balances and causes double-spending.
- If Tx2 waits behind Tx1 on `FOR UPDATE`, `Repeatable Read` keeps Tx2's *old* snapshot taken before waiting, so Tx2 still sees `$100` even after Tx1 commits a `$80` withdrawal.
- `Read Committed` takes a fresh snapshot **after** acquiring the row lock, so Tx2 sees the updated `$20` balance and rejects cleanly (`422 insufficient_funds`).

### Q2. How do you prevent deadlocks (`40P01`) when `Alice -> Bob` and `Bob -> Alice` run at the exact same millisecond?
**Short Answer:** Lock accounts in canonical sorted UUID order (`bytes.Compare`).
- Sorting `[fromID, toID]` makes every transaction lock the smaller UUID first, eliminating circular wait.
- Even then, `postgres.RetryTx` wraps transactions to retry transient `40001` / `40P01` errors (max 5 attempts, exponential backoff + jitter).

### Q3. Why mark `idempotency_keys` as `'completed'` inside the *same* Postgres transaction as the transfer?
**Short Answer:** Eliminates the crash window between moving money and saving the receipt.
- If you committed the transfer first and updated `idempotency_keys` in a second query, a crash in between would let a client retry double-charge.
- Attaching the active `pgx.Tx` on context binds ledger entries and `status = 'completed'` into one atomic commit.

### Q4. What happens if two requests use the same `Idempotency-Key` with different JSON bodies or simultaneously?
**Short Answer:** Different body → `422 idempotency_key_reused`; simultaneous → `409 request_in_progress`.
- We canonicalize JSON (`UseNumber()` + `json.Marshal`) and hash `SHA-256(method + "\n" + path + "\n" + canonicalJSON)`.
- Same body while the first request holds a fresh `< 1m` lease returns `409`; after a `1m` stale crash lease, the next retry reclaims the key; `4xx` validation errors delete `in_progress` so the caller can fix and retry.

### Q5. What happens to idempotency if Redis goes down?
**Short Answer:** `redisx.Cache` logs a `WARN` and **fails open** to Postgres.
- Redis only accelerates hot completed replays (`1h` TTL). Postgres `idempotency_keys` (`24h` TTL) remains the authoritative lock & store.
