# Current Project Position — Velocity Go Payments

Updated after: **Step 3 Complete** (`2026-12-19`) · [Step 3 Position](step-03-sqlc-config-and-wallet-api.md) · [Step 3 Q&As](../interview/step-03-sqlc-config-and-wallet-api.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **Step 0** (Tooling & GitHub) → **Step 1** (Compose & Wallet Skeleton) → **Step 2** (Double-Entry Ledger) → **Step 3** (`sqlc` + `pgx`, Platform Packages, Wallet REST API).
- **Coding Progress:** **`3 / 10`** coding steps built and verified.
- **Git & GitHub:** Branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Running Infra Now:** Postgres 17 (`localhost:5433`, 5 DBs, `wallet` at migration `2`), Redis 8 (`:6379`), NATS 2.11 (`:4222`, `:8222`).

---

## 2. What Has Been Implemented So Far
- **Step 0:** `18` verified CLIs (`go1.26.7`, `sqlc`, `buf`, `migrate`, `make`, `grpcurl`, `helm`, `k6`, `kind`), `.gitignore`, GitHub remote. ([Position](step-00-prerequisites.md) · [Q&As](../interview/step-00-prerequisites.md))
- **Step 1:** `go.mod`, `docker-compose.yml`, `cmd/wallet/main.go` (`:8081` `/healthz`, `ReadHeaderTimeout: 5s`, `10s` drain). ([Position](step-01-setup-and-skeleton.md) · [Q&As](../interview/step-01-setup-and-skeleton.md))
- **Step 2:** `deploy/postgres/01-databases.sql`, `Makefile`, `000001_init_ledger` triggers + `account_balances` view. ([Position](step-02-double-entry-ledger.md) · [Q&As](../interview/step-02-double-entry-ledger.md))
- **Step 3:** `internal/platform/{config,logging,apperr,httpx,postgres}`, `sqlc.yaml`, migration `000002_wallets`, `internal/wallet/` (`POST /v1/wallets`, deposits, balances, keyset `/entries`, `/readyz`). ([Position](step-03-sqlc-config-and-wallet-api.md) · [Q&As](../interview/step-03-sqlc-config-and-wallet-api.md))

---

## 3. What Is Left (`7 / 10` Steps Remaining)
| Step | Scope | Status |
|---|---|---|
| **Step 4** | `Read Committed` UUID-ordered `FOR UPDATE` transfers, `40001`/`40P01` retry, Postgres + Redis idempotency *(Milestone 1 Finish)* | **Next Up** |
| **Step 5** | `cmd/auth` (`:8082`, Argon2id + Ed25519 JWT + refresh families), Buf/gRPC (`:9081`), `cmd/gateway` (`:8080`, Lua rate limit) | Pending |
| **Step 6** | NATS JetStream, `outbox` (`LISTEN` + `SKIP LOCKED`), `cmd/transfer` (`:8083`) Hold/Capture saga, `cmd/notification` (`:8084`, Mailpit + DLQ) | Pending |
| **Step 7** | OpenTelemetry W3C sync + async tracing, Jaeger (`:16686`), Prometheus (`:9090`), Grafana (`:3000`) | Pending |
| **Step 8** | Testcontainers, `checkBooks` invariant, fuzzing, `/readyz` drain, distroless Docker + `-healthcheck`, k6, CI | Pending |
| **Step 9** | `cmd/webhook` (`:8085`, SSRF defense + HMAC), 4+2 `math/big` FX, Redis risk fail-to-`review`, advisory-locked reconcile + CSV | Pending |
| **Step 10** | `cmd/devca` ECDSA mTLS, `*_owner`/`*_app` DB roles, RBAC + `audit_log`, `pprof` + bulkheads, Helm/`kind`, Toxiproxy chaos 6 promises | Pending |

---

## 4. What We Have To Do Next (Step 4 Action Plan)
To achieve [Step 4 — Safe Transfers, Row Locks & Idempotency](../../docs/step-04-concurrency-and-idempotency.md):
1. Add `db/wallet/migrations/000003_idempotency.{up,down}.sql` + `LockAccountsForUpdate` (`FOR UPDATE ORDER BY id`) sqlc queries.
2. Build `internal/platform/{postgres/retry.go,redis,idempotency}` (same-tx completion, `1m` stale `in_progress` lease recovery, `422` body mismatch, `1h` Redis fast-path failing open).
3. Implement `internal/wallet/transfer.go` (`Read Committed` + `bytes.Compare` UUID lock sorting + `Transfer` HTTP handler `POST /v1/transfers`).
4. Run `20`-goroutine concurrency tests (`0` negative balances, `0` deadlocks) + idempotency Break-It checks, completing **Milestone 1**.
