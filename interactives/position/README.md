# Current Project Position — Velocity Go Payments

Updated after: **Step 1 Complete** (`2026-12-19`) · [Step 1 Position](step-01-setup-and-skeleton.md) · [Step 1 Q&As](../interview/step-01-setup-and-skeleton.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **Step 0** (Tooling & GitHub) + **Step 1** (Monorepo Skeleton, Docker Compose Infra, Wallet `:8081`).
- **Coding Progress:** **`1 / 10`** coding steps built and verified.
- **Git & GitHub:** Branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Running Containers Now:** `payments-postgres` (`:5432`), `payments-redis` (`:6379`), `payments-nats` (`:4222`, `:8222`).

---

## 2. What Has Been Implemented So Far
- **Step 0:** `18` verified CLI tools (`go1.26.7`, `sqlc`, `buf`, `migrate`, `make`, `grpcurl`, `helm`, `k6`, `kind`, etc.), `.gitignore`, `main` pushed to GitHub.
  - [Step 0 Position](step-00-prerequisites.md) · [Step 0 Q&As](../interview/step-00-prerequisites.md)
- **Step 1:** `go.mod`, `docker-compose.yml` (`postgres:17-alpine`, `redis:8-alpine`, `nats:2.11-alpine`), `cmd/wallet/main.go` (`:8081` `GET /healthz`, `ReadHeaderTimeout: 5s`, `10s` drain), `cmd/wallet/main_test.go`, `internal/platform/.gitkeep`.
  - [Step 1 Position](step-01-setup-and-skeleton.md) · [Step 1 Q&As](../interview/step-01-setup-and-skeleton.md)

---

## 3. What Is Left (`9 / 10` Steps Remaining)
| Step | Scope | Status |
|---|---|---|
| **Step 2** | 5 isolated DBs (`01-databases.sql`), `Makefile`, double-entry ledger migrations + triggers | **Next Up** |
| **Step 3** | `sqlc` + `pgxpool`, shared `internal/platform/*`, keyset pagination, Wallet REST API (`:8081`) | Pending |
| **Step 4** | `Read Committed` UUID-ordered `FOR UPDATE` transfers, `40001`/`40P01` retry, Postgres + Redis idempotency | Pending |
| **Step 5** | `cmd/auth` (`:8082`, Argon2id + Ed25519 JWT + refresh families), Buf/gRPC (`:9081`), `cmd/gateway` (`:8080`, Lua rate limit) | Pending |
| **Step 6** | NATS JetStream, `outbox` (`LISTEN` + `SKIP LOCKED`), `cmd/transfer` (`:8083`) Hold/Capture saga, `cmd/notification` (`:8084`, Mailpit + DLQ) | Pending |
| **Step 7** | OpenTelemetry W3C sync + async tracing, Jaeger (`:16686`), Prometheus (`:9090`), Grafana (`:3000`) | Pending |
| **Step 8** | Testcontainers, `checkBooks` invariant, fuzzing, `/readyz` drain, distroless Docker + `-healthcheck`, k6, CI | Pending |
| **Step 9** | `cmd/webhook` (`:8085`, SSRF defense + HMAC), 4+2 `math/big` FX, Redis risk fail-to-`review`, advisory-locked reconcile + CSV | Pending |
| **Step 10** | `cmd/devca` ECDSA mTLS, `*_owner`/`*_app` DB roles, RBAC + `audit_log`, `pprof` + bulkheads, Helm/`kind`, Toxiproxy chaos 6 promises | Pending |

---

## 4. What the Plan Is
1. Build Steps `2`–`4` to lock the **Milestone 1 Money-Safe Core**.
2. Build Steps `5`–`7` to reach the **Milestone 2 Microservices & Observability Cutoff**.
3. Build Steps `8`–`10` for **Milestone 3 Testing, Fintech Products, K8s & Chaos Verification**.
4. After each step: pass Quick Check + Break-It Lab, write `interview/step-0N-*.md` + `position/step-0N-*.md`, commit, and push.

---

## 5. What We Have To Do Next (Step 2 Action Plan)
To achieve [Step 2 — Double-Entry Ledger & Postgres Triggers](../../docs/step-02-double-entry-ledger.md):
1. Add `deploy/postgres/01-databases.sql` and mount it into `docker-compose.yml` (`postgres` init) to create `wallet`, `auth`, `transfer`, `notification`, `webhook` DBs.
2. Create `Makefile` with `migrate-up`, `migrate-down`, `sqlc`, `compose-up`, `compose-down`.
3. Create `db/wallet/migrations/000001_init_ledger.{up,down}.sql` (`accounts`, `transactions`, `entries`, `account_balances` view, `immutable_ledger_entry()` trigger, `check_transaction_balance()` `DEFERRABLE` trigger).
4. Run `make migrate-up` + Break-It SQL proofs (reject unbalanced entry, reject `UPDATE`/`DELETE`, reject cross-currency entry, test `normal_balance` arithmetic).
