# Current Project Position — Velocity Go Payments

Updated after: **Step 8 Complete** (`2026-12-19`) · [Step 8 Position](step-08-testing-ci-and-docker.md) · [Step 8 Q&As](../interview/step-08-testing-ci-and-docker.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **Step 0** + **Milestone 1 (`Steps 1–4`)** + **Milestone 2 (`Steps 5–7`)** + **Step 8** (`testcontainers-go`, `CheckBooks`, fuzzing, `/readyz` drain, distroless Docker `--profile app`, `k6`, CI).
- **Coding Progress:** **`8 / 10`** coding steps built and verified.
- **Git & GitHub:** Branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Running Infra Now (`7 / 7` healthy):** Postgres 17 (`localhost:5433`), Redis 8 (`:6379`), NATS 2.11 JetStream (`:4222`, `:8222`), Mailpit (`:1025`, `:8025`), Jaeger (`:16686`, OTLP `:4327`/`:4328`), Prometheus (`:9090`), Grafana (`:3000`).

---

## 2. What Has Been Implemented So Far
- **Steps 0–4 (Milestone 1):** Tooling, Compose, double-entry ledger triggers, `sqlc`, Wallet REST API, `Read Committed` UUID row locks, atomic idempotency. ([Step 4](step-04-concurrency-and-idempotency.md))
- **Steps 5–7 (Milestone 2 Cutoff):** `cmd/auth` (`:8082`), Ed25519 JWTs, gRPC `WalletService`/`HoldService` (`:9081`), `cmd/gateway` (`:8080`, `:9080`), NATS + transactional outbox + `cmd/transfer` (`:8083`) saga + `cmd/notification` (`:8084`), OTel W3C connected tracing + Prometheus/Grafana. ([Step 7 Position](step-07-observability.md))
- **Step 8 (Testing, Distroless & CI):** `db.Migrations` (`-migrate`), `health.Manager` (`DRAIN_DELAY`, `-healthcheck`), `testkit` (`testcontainers-go` + `CheckBooks`), `FuzzDecodeCursor`, distroless `Dockerfile` (`35.9–52.6MB`), `--profile app` Compose stack, `k6` (`4,199` reqs @ `150 RPS`, `0%` errors, `p95=6.92ms`), pinned `.github/workflows/ci.yml`. ([Position](step-08-testing-ci-and-docker.md) · [Q&As](../interview/step-08-testing-ci-and-docker.md))

---

## 3. What Is Left (`2 / 10` Steps Remaining)
| Step | Scope | Status |
|---|---|---|
| **Step 9** | `cmd/webhook` (`:8085`, SSRF defense + HMAC), 4+2 `math/big` FX, Redis risk fail-to-`review`, advisory-locked reconcile + CSV | **Next Up** |
| **Step 10** | `cmd/devca` ECDSA mTLS, `*_owner`/`*_app` DB roles, RBAC + `audit_log`, `pprof` + bulkheads, Helm/`kind`, Toxiproxy chaos 6 promises | Pending |

---

## 4. What We Have To Do Next (Step 9 Action Plan)
To achieve [Step 9 — Webhooks, Multi-Currency FX, Fraud/Risk & Reconciliation](../../docs/step-09-webhooks-fx-risk-and-reconciliation.md):
1. Create `db/webhook/migrations/000001_init_webhooks.*` + `cmd/webhook` (`:8085`) with SSRF-hardened `net.Dialer.Control`, HMAC-SHA256 Standard Webhooks signing, NATS pull consumers, and `--profile app` Compose/Prometheus entries.
2. Create `db/wallet/migrations/000006_fx.*` + `internal/fx` exact `math/big` (`10^10`, directed `floor`/`ceil` rounding) + 6-entry atomic FX `Convert` + Gateway `/v1/fx/*` gRPC routes.
3. Create `db/transfer/migrations/000003_risk.*` + `internal/transfer/risk/` Redis sliding-window Lua check failing safely to `in_review`, plus `approve`/`reject` handlers and 24h auto-reaper.
4. Create `db/wallet/migrations/000007_job_runs.*` + `internal/platform/job/` (`pg_advisory_lock` on dedicated `*pgx.Conn`) + `internal/wallet/reconcile.go` + formula-safe streaming CSV statement export.
