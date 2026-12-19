# Current Project Position — Velocity Go Payments

Updated after: **Step 6 Complete** (`2026-12-19`) · [Step 6 Position](step-06-events-outbox-sagas-notifications.md) · [Step 6 Q&As](../interview/step-06-events-outbox-sagas-notifications.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **Step 0** + **Milestone 1 (`Steps 1–4`)** + **Steps 5–6** (`auth`, `gateway`, `wallet`, `transfer` saga, `notification` + outbox + NATS + Mailpit).
- **Coding Progress:** **`6 / 10`** coding steps built and verified.
- **Git & GitHub:** Branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Running Infra Now:** Postgres 17 (`localhost:5433`, `wallet` v4, `auth` v1, `transfer` v1, `notification` v1), Redis 8 (`:6379`), NATS 2.11 JetStream (`:4222`, `:8222`), Mailpit (`:1025`, `:8025`).

---

## 2. What Has Been Implemented So Far
- **Steps 0–4 (Milestone 1):** Tooling, Compose, double-entry ledger triggers, `sqlc`, Wallet REST API, `Read Committed` UUID row locks, atomic idempotency. ([Step 4](step-04-concurrency-and-idempotency.md))
- **Step 5:** `cmd/auth` (`:8082`), Ed25519 JWTs, refresh family rotation, Buf/gRPC `WalletService` (`:9081`), `cmd/gateway` (`:8080`, Lua rate limit). ([Position](step-05-auth-grpc-and-gateway.md) · [Q&As](../interview/step-05-auth-grpc-and-gateway.md))
- **Step 6:** `natsx`/`events`/`outbox` (`LISTEN` + `SKIP LOCKED`), `HoldService`, `cmd/transfer` (`:8083`) Hold→Capture/Release saga, `cmd/notification` (`:8084`) Mailpit + DLQ. ([Position](step-06-events-outbox-sagas-notifications.md) · [Q&As](../interview/step-06-events-outbox-sagas-notifications.md))

---

## 3. What Is Left (`4 / 10` Steps Remaining)
| Step | Scope | Status |
|---|---|---|
| **Step 7** | OpenTelemetry W3C sync + async tracing, Jaeger (`:16686`), Prometheus (`:9090`), Grafana (`:3000`) *(Milestone 2 Portfolio Cutoff)* | **Next Up** |
| **Step 8** | Testcontainers, `checkBooks` invariant, fuzzing, `/readyz` drain, distroless Docker + `-healthcheck`, k6, CI | Pending |
| **Step 9** | `cmd/webhook` (`:8085`, SSRF defense + HMAC), 4+2 `math/big` FX, Redis risk fail-to-`review`, advisory-locked reconcile + CSV | Pending |
| **Step 10** | `cmd/devca` ECDSA mTLS, `*_owner`/`*_app` DB roles, RBAC + `audit_log`, `pprof` + bulkheads, Helm/`kind`, Toxiproxy chaos 6 promises | Pending |

---

## 4. What We Have To Do Next (Step 7 Action Plan)
To achieve [Step 7 — Observability: OpenTelemetry, Jaeger, Prometheus & Grafana](../../docs/step-07-observability.md):
1. Add `jaeger` (note `:4317` host collision -> `${JAEGER_OTLP_GRPC_PORT:-4327}:4317`, `${JAEGER_OTLP_HTTP_PORT:-4328}:4318`, `:16686`), `prometheus` (`:9090`), `grafana` (`:3000`) + provisioned YAML/dashboard configs under `deploy/`.
2. Build `internal/platform/telemetry/` (OTel SDK + OTLP HTTP/gRPC, `pgx.QueryTracer` without SQL args, `HTTPMetrics` keyed by `r.Pattern`, business/outbox/pool metrics, trace carrier `InjectMap`/`ExtractMap`).
3. Add `trace_context JSONB` migrations to `wallet.outbox`, `transfer.transfers`, and `transfer.outbox` so spans propagate across Postgres queues & NATS into `notification`.
4. Wire all 5 services (`gateway`, `wallet`, `auth`, `transfer`, `notification`), verify end-to-end waterfall in Jaeger & `/metrics` in Prometheus, write Step 7 MDs, commit, and push.
