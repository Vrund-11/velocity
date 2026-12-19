# Current Project Position — Velocity Go Payments

Updated after: **Step 2 Complete** (`2026-12-19`) · [Step 2 Position](step-02-double-entry-ledger.md) · [Step 2 Q&As](../interview/step-02-double-entry-ledger.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **Step 0** (Tooling & GitHub) + **Step 1** (Compose & Wallet `:8081`) + **Step 2** (5 Isolated DBs & Double-Entry Ledger Triggers).
- **Coding Progress:** **`2 / 10`** coding steps built and verified.
- **Git & GitHub:** Branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Running Infra Now:** Postgres 17 (`localhost:5433` → container `:5432` to avoid host PG 18 collision, 5 DBs created), Redis 8 (`:6379`), NATS 2.11 (`:4222`, `:8222`).

---

## 2. What Has Been Implemented So Far
- **Step 0:** `18` verified CLIs (`go1.26.7`, `sqlc`, `buf`, `migrate`, `make`, `grpcurl`, `helm`, `k6`, `kind`), `.gitignore`, GitHub remote. ([Position](step-00-prerequisites.md) · [Q&As](../interview/step-00-prerequisites.md))
- **Step 1:** `go.mod`, `docker-compose.yml`, `cmd/wallet/main.go` (`:8081` `/healthz`, `ReadHeaderTimeout: 5s`, `10s` drain), `cmd/wallet/main_test.go`. ([Position](step-01-setup-and-skeleton.md) · [Q&As](../interview/step-01-setup-and-skeleton.md))
- **Step 2:** `deploy/postgres/01-databases.sql`, `Makefile`, `db/wallet/migrations/000001_init_ledger.{up,down}.sql` (append-only + deferred balance triggers + `account_balances` view). ([Position](step-02-double-entry-ledger.md) · [Q&As](../interview/step-02-double-entry-ledger.md))

---

## 3. What Is Left (`8 / 10` Steps Remaining)
| Step | Scope | Status |
|---|---|---|
| **Step 3** | `sqlc` + `pgxpool`, shared `internal/platform/*`, keyset pagination, Wallet REST API (`:8081`) | **Next Up** |
| **Step 4** | `Read Committed` UUID-ordered `FOR UPDATE` transfers, `40001`/`40P01` retry, Postgres + Redis idempotency | Pending |
| **Step 5** | `cmd/auth` (`:8082`, Argon2id + Ed25519 JWT + refresh families), Buf/gRPC (`:9081`), `cmd/gateway` (`:8080`, Lua rate limit) | Pending |
| **Step 6** | NATS JetStream, `outbox` (`LISTEN` + `SKIP LOCKED`), `cmd/transfer` (`:8083`) Hold/Capture saga, `cmd/notification` (`:8084`, Mailpit + DLQ) | Pending |
| **Step 7** | OpenTelemetry W3C sync + async tracing, Jaeger (`:16686`), Prometheus (`:9090`), Grafana (`:3000`) | Pending |
| **Step 8** | Testcontainers, `checkBooks` invariant, fuzzing, `/readyz` drain, distroless Docker + `-healthcheck`, k6, CI | Pending |
| **Step 9** | `cmd/webhook` (`:8085`, SSRF defense + HMAC), 4+2 `math/big` FX, Redis risk fail-to-`review`, advisory-locked reconcile + CSV | Pending |
| **Step 10** | `cmd/devca` ECDSA mTLS, `*_owner`/`*_app` DB roles, RBAC + `audit_log`, `pprof` + bulkheads, Helm/`kind`, Toxiproxy chaos 6 promises | Pending |

---

## 4. What We Have To Do Next (Step 3 Action Plan)
To achieve [Step 3 — sqlc, Platform Packages & Wallet API](../../docs/step-03-sqlc-config-and-wallet-api.md):
1. Add `internal/platform/{config,logging,apperr,httpx,postgres}` packages.
2. Add `db/wallet/migrations/000002_wallet_api.{up,down}.sql` (`accounts.kind`, `reference_id`, `transactions.reference_id` idempotency constraint) and seed system `settlement` account.
3. Configure `sqlc.yaml`, write `db/wallet/queries/wallet.sql`, run `make sqlc` to generate `internal/wallet/db/`.
4. Build `internal/wallet/{service,handler}.go` (`POST /v1/wallets`, `GET /v1/wallets/{id}`, `POST /v1/wallets/{id}/deposit`, `GET /v1/wallets/{id}/entries`) + wire `cmd/wallet/main.go`.
5. Run integration & `httptest` Quick Checks + Break-It Lab, write Step 3 MDs, commit, and push to GitHub.
