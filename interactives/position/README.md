# Current Project Position — Velocity Go Payments

Updated after: **Step 10 Complete — Full Curriculum Complete (`10 / 10`)** (`2026-12-19`) · [Step 10 Position](step-10-security-perf-k8s-and-chaos.md) · [Step 10 Q&As](../interview/step-10-security-perf-k8s-and-chaos.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **All `10 / 10` Coding Steps (`Step 0`–`Step 10`) Built & Verified!**
- **Course Coverage:** All `24` episodes implemented with unit tests, Testcontainers integration suites, Break-It Labs, Load Testing, Helm Charts, and Chaos GameDay verification.
- **Git & GitHub:** Branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Running Infra (`7 / 7` healthy):** Postgres 17 (`localhost:5433`, all 5 DBs + `*_owner`/`*_app` roles), Redis 8 (`:6379`), NATS 2.11 JetStream (`:4222`, `:8222`), Mailpit (`:1025`, `:8025`), Jaeger (`:16686`), Prometheus (`:9090`), Grafana (`:3000`).

---

## 2. Full Architecture & Milestones Built
- **Milestone 1 — Core Money Safety (`Steps 1–4`):** Per-service DBs, append-only double-entry ledger, `sqlc`, Wallet REST API, `Read Committed` canonical UUID row locking, Redis + Postgres atomic idempotency. ([Step 4](step-04-concurrency-and-idempotency.md))
- **Milestone 2 — Microservices & Tracing (`Steps 5–7`):** `cmd/auth` (Argon2id + Ed25519 JWT + token family rotation + `roles`), Buf/gRPC `WalletService` + `HoldService`, `cmd/gateway`, NATS + transactional outbox + `cmd/transfer` saga + `cmd/notification`, OTel W3C connected 5-service tracing + Prometheus/Grafana. ([Step 7](step-07-observability.md))
- **Milestone 3 — Production, Hardening & Chaos (`Steps 8–10`):**
  - **Step 8:** `testkit` (`testcontainers-go` + `CheckBooks`), `FuzzDecodeCursor`, `/readyz` `DRAIN_DELAY`, distroless `Dockerfile`, `--profile app`, `k6` (`4,199` reqs @ `150 RPS`), pinned CI. ([Step 8](step-08-testing-ci-and-docker.md))
  - **Step 9:** `cmd/webhook` (`:8085`, `net.Dialer.Control` SSRF + Standard Webhooks HMAC), 4+2 `math/big` FX, Redis Lua ZSET risk fail-to-`in_review`, advisory-locked reconcile + formula-safe CSV. ([Step 9](step-09-webhooks-fx-risk-and-reconciliation.md))
  - **Step 10:** `cmd/devca` ECDSA mTLS + SAN allowlists, `02-roles.sql`, `RequireRole("reviewer")` RBAC + `audit_log`, `sync.Pool` proxy, `reports` bulkhead + `CONCURRENTLY INCLUDE` index + `pprof`, `kind`/Helm charts, Toxiproxy GameDay verifying **all 6 Money Promises**. ([Step 10](step-10-security-perf-k8s-and-chaos.md))

---

## 3. Recommended Practice & Interview Drills
1. Run `make test` for instant `-short` unit tests, `make test-integration` (`go test -p 4 ./...`) for full Testcontainers + `CheckBooks` suites.
2. Practice every **Break-It Lab** and `interactives/interview/` step Q&A (`Step 0`–`Step 10`) without reading source files.
3. Run `make chaos-up && go run ./cmd/chaos -faults chaos/gameday.sh` anytime to watch sagas, outboxes, and ledger books survive live crashes.
