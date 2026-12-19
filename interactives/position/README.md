# Current Project Position — Velocity Go Payments

Updated after: **Step 7 Complete (Milestone 2 Cutoff)** (`2026-12-19`) · [Step 7 Position](step-07-observability.md) · [Step 7 Q&As](../interview/step-07-observability.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **Step 0** + **Milestone 1 (`Steps 1–4`)** + **Milestone 2 (`Steps 5–7`)** (`auth`, `gateway`, `wallet`, `transfer` saga, `notification` + full OpenTelemetry/Jaeger/Prometheus/Grafana observability).
- **Coding Progress:** **`7 / 10`** coding steps built and verified.
- **Git & GitHub:** Branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Running Infra Now (`7 / 7` healthy):** Postgres 17 (`localhost:5433`, `wallet` v5, `auth` v1, `transfer` v2, `notification` v1), Redis 8 (`:6379`), NATS 2.11 JetStream (`:4222`, `:8222`), Mailpit (`:1025`, `:8025`), Jaeger (`:16686`, OTLP `:4327`/`:4328`), Prometheus (`:9090`), Grafana (`:3000`).

---

## 2. What Has Been Implemented So Far
- **Steps 0–4 (Milestone 1):** Tooling, Compose, double-entry ledger triggers, `sqlc`, Wallet REST API, `Read Committed` UUID row locks, atomic idempotency. ([Step 4](step-04-concurrency-and-idempotency.md))
- **Step 5:** `cmd/auth` (`:8082`), Ed25519 JWTs, refresh family rotation, Buf/gRPC `WalletService` (`:9081`), `cmd/gateway` (`:8080`, Lua rate limit). ([Position](step-05-auth-grpc-and-gateway.md) · [Q&As](../interview/step-05-auth-grpc-and-gateway.md))
- **Step 6:** `natsx`/`events`/`outbox` (`LISTEN` + `SKIP LOCKED`), `HoldService`, `cmd/transfer` (`:8083`) Hold→Capture/Release saga, `cmd/notification` (`:8084`) Mailpit + DLQ. ([Position](step-06-events-outbox-sagas-notifications.md) · [Q&As](../interview/step-06-events-outbox-sagas-notifications.md))
- **Step 7 (Milestone 2 Cutoff):** OTel W3C sync + async `trace_context JSONB` + case-insensitive NATS headers, Jaeger 57-span 5-service trace, `r.Pattern` bounded RED + business/outbox/DLQ Prometheus metrics (`gateway:9080`, `:8081–:8084`), pre-provisioned Grafana `Payments Overview`. ([Position](step-07-observability.md) · [Q&As](../interview/step-07-observability.md))

---

## 3. What Is Left (`3 / 10` Steps Remaining — Milestone 3)
| Step | Scope | Status |
|---|---|---|
| **Step 8** | Testcontainers, `checkBooks` invariant, fuzzing, `/readyz` drain, distroless Docker + `-healthcheck`, k6, CI | **Next Up** |
| **Step 9** | `cmd/webhook` (`:8085`, SSRF defense + HMAC), 4+2 `math/big` FX, Redis risk fail-to-`review`, advisory-locked reconcile + CSV | Pending |
| **Step 10** | `cmd/devca` ECDSA mTLS, `*_owner`/`*_app` DB roles, RBAC + `audit_log`, `pprof` + bulkheads, Helm/`kind`, Toxiproxy chaos 6 promises | Pending |

---

## 4. What We Have To Do Next (Step 8 Action Plan)
To achieve [Step 8 — Testcontainers, Fuzzing, k6, Distroless Docker & CI](../../docs/step-08-testing-ci-and-docker.md):
1. Implement `internal/platform/testkit/` (`Postgres` + embedded migrations, `Redis`, `NATS`, `checkBooks` double-entry/hold audit) and `internal/platform/health/` (`/healthz`, `/readyz` with `SIGTERM` `DRAIN_DELAY` `503` flip, `-healthcheck` CLI flag).
2. Add `db/migrations.go` (`//go:embed`) + `-migrate` flag on `wallet`, `auth`, `transfer`, `notification`, and `FuzzDecodeCursor` (`internal/wallet/`).
3. Add distroless `Dockerfile`, `.dockerignore`, `--profile app` Compose services, `loadtest/transfers.js` (`k6`), and `.github/workflows/ci.yml`.
4. Verify `-race` suite (Linux container), fuzzing, `docker compose --profile app up -d --build --wait`, drain `503`, and `k6` thresholds, then write Step 8 MDs, commit, and push.
