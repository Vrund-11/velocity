# Current Project Position — Velocity Go Payments

Updated after: **Step 9 Complete** (`2026-12-19`) · [Step 9 Position](step-09-webhooks-fx-risk-and-reconciliation.md) · [Step 9 Q&As](../interview/step-09-webhooks-fx-risk-and-reconciliation.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **Steps 0–9** (`auth`, `gateway`, `wallet`, `transfer` saga+risk, `notification`, `webhook` SSRF/HMAC, FX 6-entry engine, advisory-locked reconciliation + streaming CSV, observability, Testcontainers, distroless Docker, k6, CI).
- **Coding Progress:** **`9 / 10`** coding steps built and verified.
- **Git & GitHub:** Branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Running Infra Now (`7 / 7` healthy):** Postgres 17 (`localhost:5433`, including `webhook` v1, `wallet` v7, `transfer` v3), Redis 8 (`:6379`), NATS 2.11 JetStream (`:4222`, `:8222`), Mailpit (`:1025`, `:8025`), Jaeger (`:16686`), Prometheus (`:9090`), Grafana (`:3000`).

---

## 2. What Has Been Implemented So Far
- **Steps 0–4 (Milestone 1):** Tooling, Compose, double-entry ledger triggers, `sqlc`, Wallet REST API, `Read Committed` UUID row locks, atomic idempotency. ([Step 4](step-04-concurrency-and-idempotency.md))
- **Steps 5–7 (Milestone 2 Cutoff):** `auth`, `wallet` gRPC, `gateway`, NATS + outbox + `transfer` saga + `notification`, OTel W3C connected tracing + Prometheus/Grafana. ([Step 7 Position](step-07-observability.md))
- **Step 8:** `testkit` (`testcontainers-go` + `CheckBooks`), `FuzzDecodeCursor`, `/readyz` drain, distroless `Dockerfile`, `--profile app`, `k6`, pinned CI. ([Step 8 Position](step-08-testing-ci-and-docker.md))
- **Step 9:** `cmd/webhook` (`:8085`, `net.Dialer.Control` SSRF + Standard Webhooks HMAC), `internal/fx` 4+2 `math/big` FX, Redis Lua ZSET risk fail-to-`in_review` + approve/reject/reaper, `pg_advisory_lock` reconcile + formula-safe streaming CSV. ([Position](step-09-webhooks-fx-risk-and-reconciliation.md) · [Q&As](../interview/step-09-webhooks-fx-risk-and-reconciliation.md))

---

## 3. What Is Left (`1 / 10` Step Remaining — Capstone)
| Step | Scope | Status |
|---|---|---|
| **Step 10** | `cmd/devca` ECDSA mTLS, `*_owner`/`*_app` DB roles, RBAC + `audit_log`, `pprof` + bulkheads, Helm/`kind`, Toxiproxy chaos 6 promises | **Next Up (Final)** |

---

## 4. What We Have To Do Next (Step 10 Action Plan)
To achieve [Step 10 — Security, Performance, Kubernetes & Chaos Engineering](../../docs/step-10-security-perf-k8s-and-chaos.md):
1. Build `cmd/devca` + `internal/platform/mtls/` (SAN peer verification across internal gRPC & HTTP), `02-roles.sql` least-privilege Postgres roles, `role`/`audit_log` RBAC on `/approve`/`/reject`, and gateway security headers.
2. Add `pprof`, `sync.Pool` / `b.Loop` benchmark (`benchstat`), `reports` pool bulkhead + `statement_timeout`, and `CONCURRENTLY INCLUDE` partial statement index migration.
3. Add `deploy/kind/` + `deploy/helm/payments/` charts (`helm lint`, templates, PDB, HPA, NetworkPolicy) and `cmd/chaos` Toxiproxy GameDay suite verifying all 6 money promises.
4. Run full verification + `verify_md_layout.js`, write final Step 10 MDs (`10/10`), commit, and push to GitHub.
