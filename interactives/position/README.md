# Current Project Position — Velocity Go Payments

Updated after: **Step 4 Complete (Milestone 1 Core Money Safety Complete)** (`2026-12-19`) · [Step 4 Position](step-04-concurrency-and-idempotency.md) · [Step 4 Q&As](../interview/step-04-concurrency-and-idempotency.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **Step 0** + **Milestone 1 (`Steps 1–4`)** — Money-safe double-entry ledger, `sqlc` Wallet REST API, `Read Committed` UUID-ordered row-locked transfers, and atomic Postgres + Redis idempotency.
- **Coding Progress:** **`4 / 10`** coding steps built and verified (`Milestone 1 / 3` complete!).
- **Git & GitHub:** Branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Running Infra Now:** Postgres 17 (`localhost:5433`, `wallet` at migration `3`), Redis 8 (`:6379`), NATS 2.11 (`:4222`, `:8222`).

---

## 2. What Has Been Implemented So Far
- **Step 0:** `18` verified CLIs (`go1.26.7`, `sqlc`, `buf`, `migrate`, `make`, `grpcurl`, `helm`, `k6`, `kind`), `.gitignore`, GitHub remote. ([Position](step-00-prerequisites.md) · [Q&As](../interview/step-00-prerequisites.md))
- **Step 1:** `go.mod`, `docker-compose.yml`, `cmd/wallet/main.go` (`:8081` `/healthz`, `ReadHeaderTimeout: 5s`, `10s` drain). ([Position](step-01-setup-and-skeleton.md) · [Q&As](../interview/step-01-setup-and-skeleton.md))
- **Step 2:** `deploy/postgres/01-databases.sql`, `Makefile`, `000001_init_ledger` triggers + `account_balances`. ([Position](step-02-double-entry-ledger.md) · [Q&As](../interview/step-02-double-entry-ledger.md))
- **Step 3:** `internal/platform/{config,logging,apperr,httpx,postgres}`, `sqlc.yaml`, migration `000002_wallets`, `internal/wallet/` (`POST /v1/wallets`, deposits, balances, keyset `/entries`, `/readyz`). ([Position](step-03-sqlc-config-and-wallet-api.md) · [Q&As](../interview/step-03-sqlc-config-and-wallet-api.md))
- **Step 4:** `postgres/retry.go`, `platform/redis`, `platform/idempotency`, migration `000003_idempotency_keys`, `internal/wallet/transfer.go` (`Read Committed` + UUID sort `FOR UPDATE`), `POST /v1/transfers`. ([Position](step-04-concurrency-and-idempotency.md) · [Q&As](../interview/step-04-concurrency-and-idempotency.md))

---

## 3. What Is Left (`6 / 10` Steps Remaining)
| Step | Scope | Status |
|---|---|---|
| **Step 5** | `cmd/auth` (`:8082`, Argon2id + Ed25519 JWT + refresh families), Buf/gRPC (`:9081`), `cmd/gateway` (`:8080`, Lua rate limit) | **Next Up (Milestone 2 Start)** |
| **Step 6** | NATS JetStream, `outbox` (`LISTEN` + `SKIP LOCKED`), `cmd/transfer` (`:8083`) Hold/Capture saga, `cmd/notification` (`:8084`, Mailpit + DLQ) | Pending |
| **Step 7** | OpenTelemetry W3C sync + async tracing, Jaeger (`:16686`), Prometheus (`:9090`), Grafana (`:3000`) | Pending |
| **Step 8** | Testcontainers, `checkBooks` invariant, fuzzing, `/readyz` drain, distroless Docker + `-healthcheck`, k6, CI | Pending |
| **Step 9** | `cmd/webhook` (`:8085`, SSRF defense + HMAC), 4+2 `math/big` FX, Redis risk fail-to-`review`, advisory-locked reconcile + CSV | Pending |
| **Step 10** | `cmd/devca` ECDSA mTLS, `*_owner`/`*_app` DB roles, RBAC + `audit_log`, `pprof` + bulkheads, Helm/`kind`, Toxiproxy chaos 6 promises | Pending |

---

## 4. What We Have To Do Next (Step 5 Action Plan)
To achieve [Step 5 — Auth, gRPC & API Gateway](../../docs/step-05-auth-grpc-and-gateway.md):
1. Generate Ed25519 dev keys (`make keys` -> `secrets/dev-{private,public}.pem`), build `internal/platform/authn/` (`EdDSA` pinned JWTs, Argon2id PHC + semaphore + dummy hash), and implement `cmd/auth` (`:8082`) + `db/auth` migrations/queries (rotating refresh token families).
2. Add `buf.yaml`, `buf.gen.yaml`, `proto/wallet/v1/wallet.proto`, `make proto` (`gen/wallet/v1/`), `internal/platform/grpcx/`, `internal/wallet/walletclient/`, and `WalletService` gRPC server (`:9081`) enforcing JWT `sub` tenant ownership (`404` on cross-user access).
3. Build `cmd/gateway` (`:8080`) with `internal/platform/ratelimit/` (Lua Redis token bucket, fail-open), reverse proxy to `auth`, and JSON→gRPC translation to `wallet`.
4. Verify via `grpcurl` + Go tests + Break-It Lab (`HS256` alg confusion, refresh theft revoke, cross-tenant `404`, rate limit `429`), write Step 5 MDs, commit, and push.
