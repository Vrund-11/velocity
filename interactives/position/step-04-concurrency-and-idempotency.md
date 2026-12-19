# Step 4 Position — Concurrency, Row Locks & Idempotency (Milestone 1 Complete)

Completed: **Yes (`2026-12-19`)** · [Step 4 Spec](../../docs/step-04-concurrency-and-idempotency.md) · [Step 4 Q&As](../interview/step-04-concurrency-and-idempotency.md) · [Overall Position](README.md)

---

### Where We Stood Before Step 4
- `Step 3` supported wallet creation and single-sided deposits from `settlement`, but had no wallet-to-wallet transfers, no `FOR UPDATE` locking, and no `Idempotency-Key` replay safety.

### What Was Implemented in Step 4
- [db/wallet/migrations/000003_idempotency_keys.{up,down}.sql](../../db/wallet/migrations/000003_idempotency_keys.up.sql) — `idempotency_keys` PK `(scope, key)` with `status` (`in_progress`/`completed`), `locked_at`, `expires_at` index.
- [db/wallet/queries/wallet.sql](../../db/wallet/queries/wallet.sql) — Added `LockAccountForUpdate` (`FOR UPDATE`) and regenerated `walletdb`.
- [internal/platform/postgres/retry.go](../../internal/platform/postgres/retry.go) — `RetryTx` (exponential backoff + full jitter on `40001`/`40P01` only).
- [internal/platform/redis/cache.go](../../internal/platform/redis/cache.go) — Fail-open `1h` Redis fast-path cache (`cache_test.go` exercises dead Redis error path).
- [internal/platform/idempotency/idempotency.go](../../internal/platform/idempotency/idempotency.go) — Canonical JSON SHA-256 fingerprint, `1m` stale lease reclaim, `422` payload mismatch, `409` active conflict, same-tx completion, `4xx` cleanup.
- [internal/wallet/transfer.go](../../internal/wallet/transfer.go), [internal/wallet/http.go](../../internal/wallet/http.go), [cmd/wallet/main.go](../../cmd/wallet/main.go) — `Read Committed` + `bytes.Compare` UUID lock ordering + `POST /v1/transfers` + idempotency middleware on deposits & transfers.

### Verified Checks (`Milestone 1 Green`)
- `go vet ./...`, `staticcheck ./...`, `go test -count=1 ./...` → **ALL PASS**:
  - `TestConcurrentTransfersAndInvariant`: `200` concurrent goroutines across 4 wallets → `177` succeeded, `total=40000` exact, `0` overdraws, `0` deadlocks, `debits == credits` exact.
  - `TestIdempotencyStormReuseStaleLeaseAndRedisFailOpen`: `20`-goroutine storm (`1` charge), replay `Idempotency-Replayed: true`, `422` key reuse mismatch, `409` fresh lease, stale `>1m` lease reclaim, and Postgres fallback when Redis cache unavailable.
  - `TestCacheFailsOpenOnRedisError`: dead Redis port falls back cleanly without failing requests.

### Milestone 1 Summary (`4 / 10` Built)
- **What works right now:** Money-safe Postgres double-entry wallet & transfer server (`:8081`) backed by Postgres 17 + Redis 8 + NATS 2.11.
- **Next Milestone:** **Milestone 2 (`Steps 5–7`)** — Auth (`Ed25519` JWT + Argon2id + refresh families), Buf/gRPC, API Gateway (`:8080`), NATS Outbox + Hold/Capture Sagas + Notifications, and OpenTelemetry Observability.
