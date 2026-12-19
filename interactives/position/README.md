# Current Project Position — Velocity Go Payments

Updated after: **Step 5 Complete (Milestone 2 Started)** (`2026-12-19`) · [Step 5 Position](step-05-auth-grpc-and-gateway.md) · [Step 5 Q&As](../interview/step-05-auth-grpc-and-gateway.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **Step 0** + **Milestone 1 (`Steps 1–4`)** + **Step 5** (Auth Service `:8082`, Wallet gRPC `:9081`, API Gateway `:8080`).
- **Coding Progress:** **`5 / 10`** coding steps built and verified (**50%**!).
- **Git & GitHub:** Branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Running Infra Now:** Postgres 17 (`localhost:5433`, `wallet` v3, `auth` v1), Redis 8 (`:6379`), NATS 2.11 (`:4222`, `:8222`).

---

## 2. What Has Been Implemented So Far
- **Step 0:** `18` verified CLIs (`go1.26.7`, `sqlc`, `buf`, `migrate`, `make`, `grpcurl`, `helm`, `k6`, `kind`), `.gitignore`, GitHub remote. ([Position](step-00-prerequisites.md) · [Q&As](../interview/step-00-prerequisites.md))
- **Step 1:** `go.mod`, `docker-compose.yml`, `cmd/wallet/main.go` (`:8081` `/healthz`, `ReadHeaderTimeout: 5s`, `10s` drain). ([Position](step-01-setup-and-skeleton.md) · [Q&As](../interview/step-01-setup-and-skeleton.md))
- **Step 2:** `deploy/postgres/01-databases.sql`, `Makefile`, `000001_init_ledger` triggers + `account_balances`. ([Position](step-02-double-entry-ledger.md) · [Q&As](../interview/step-02-double-entry-ledger.md))
- **Step 3:** `internal/platform/{config,logging,apperr,httpx,postgres}`, `sqlc.yaml`, `000002_wallets`, `internal/wallet/` REST API. ([Position](step-03-sqlc-config-and-wallet-api.md) · [Q&As](../interview/step-03-sqlc-config-and-wallet-api.md))
- **Step 4:** `postgres/retry.go`, `platform/redis`, `platform/idempotency`, `000003_idempotency_keys`, `internal/wallet/transfer.go`, `POST /v1/transfers`. ([Position](step-04-concurrency-and-idempotency.md) · [Q&As](../interview/step-04-concurrency-and-idempotency.md))
- **Step 5:** `authn`, `grpcx`, `ratelimit`, `cmd/auth` (`:8082`), `proto/wallet/v1` + `gen/wallet/v1`, `walletclient`, `wallet` gRPC (`:9081`), `cmd/gateway` (`:8080`). ([Position](step-05-auth-grpc-and-gateway.md) · [Q&As](../interview/step-05-auth-grpc-and-gateway.md))

---

## 3. What Is Left (`5 / 10` Steps Remaining)
| Step | Scope | Status |
|---|---|---|
| **Step 6** | NATS JetStream, `outbox` (`LISTEN` + `SKIP LOCKED`), `cmd/transfer` (`:8083`) Hold/Capture saga, `cmd/notification` (`:8084`, Mailpit + DLQ) | **Next Up** |
| **Step 7** | OpenTelemetry W3C sync + async tracing, Jaeger (`:16686`), Prometheus (`:9090`), Grafana (`:3000`) *(Milestone 2 Cutoff)* | Pending |
| **Step 8** | Testcontainers, `checkBooks` invariant, fuzzing, `/readyz` drain, distroless Docker + `-healthcheck`, k6, CI | Pending |
| **Step 9** | `cmd/webhook` (`:8085`, SSRF defense + HMAC), 4+2 `math/big` FX, Redis risk fail-to-`review`, advisory-locked reconcile + CSV | Pending |
| **Step 10** | `cmd/devca` ECDSA mTLS, `*_owner`/`*_app` DB roles, RBAC + `audit_log`, `pprof` + bulkheads, Helm/`kind`, Toxiproxy chaos 6 promises | Pending |

---

## 4. What We Have To Do Next (Step 6 Action Plan)
To achieve [Step 6 — NATS JetStream, Transactional Outbox, Sagas & Mailpit](../../docs/step-06-events-outbox-sagas-notifications.md):
1. Add `mailpit` (`:1025`, `:8025`) to `docker-compose.yml` and build `internal/platform/{natsx,events,outbox}` (`WALLET` & `TRANSFER` streams, `LISTEN outbox` + `FOR UPDATE SKIP LOCKED` relay).
2. Add `holds` table (`000004_holds`) + `HoldService` (`HoldFunds`, `CaptureHold`, `ReleaseHold`) to `proto/wallet/v1/wallet.proto` & `wallet`.
3. Build `cmd/transfer` (`:8083`) + `db/transfer` migrations + Hold→Capture/Release saga orchestrator + wire `gateway` `/v1/transfers` to `transfer`.
4. Build `cmd/notification` (`:8084`) + `db/notification` (`ON CONFLICT DO NOTHING` dedup + `dead_letters` after `MaxDeliver: 5`) + `auth` `/internal/users/{id}`.
5. Test Mailpit delivery, outbox crash recovery, and DLQ handling, write Step 6 MDs, commit, and push.
