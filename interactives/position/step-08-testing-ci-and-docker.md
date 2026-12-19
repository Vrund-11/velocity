# Project Position — After Step 8 (Testing, Distroless Docker, k6 & CI Complete)

Completed: `2026-12-19` · Spec: [Step 8 Spec](../../docs/step-08-testing-ci-and-docker.md) · Q&As: [Step 8 Q&As](../interview/step-08-testing-ci-and-docker.md) · Overview: [Position Home](README.md)

---

## 1. What Was Implemented in Step 8
- **Testcontainers & Ledger Invariant Kit (`internal/platform/testkit/`, `db/migrations.go`):**
  - `db.Migrations` (`//go:embed */migrations/*.sql`) + `db.MigrateService(dsn, service)` via `golang-migrate/v4` `pgx/v5` + `-migrate` flag on `wallet`, `auth`, `transfer`, `notification`.
  - `testkit.StartPostgres`, `StartRedis`, `StartNATS`, `RunMain` (per-package container reuse in `TestMain`, skipped on `-short`), and `CheckBooks` / `RegisterCheckBooks` (`REPEATABLE READ` ledger audit).
  - Wired `RunMain` across `wallet`, `transfer`, `auth`, `notification`, `idempotency`, `gateway`, `ratelimit`.
- **Fuzzing & Input Hardening (`internal/wallet/`):**
  - Added `1KB` cursor length guard in `DecodeCursor` + `FuzzDecodeCursor` (`fuzz_test.go`).
- **Health Probes & Distroless Delivery (`internal/platform/health/`, `Dockerfile`, `.dockerignore`, `docker-compose.yml`):**
  - `health.Manager`: process-only `/healthz` (`200`), DB-checked `/readyz` flipping immediately to `503` across `DRAIN_DELAY` on `SIGTERM`, plus `-healthcheck` flag (`2s` HTTP probe) on all 5 binaries.
  - Multi-stage distroless `Dockerfile` (`CGO_ENABLED=0`, `-trimpath`, `-s -w -X main.version`, `nonroot:nonroot`) + strict `.dockerignore`.
  - `docker-compose.yml` `--profile app`: 4 `*-migrate` init containers + 5 distroless runtime containers.
- **Load Testing & CI (`loadtest/transfers.js`, `.github/workflows/ci.yml`, `Makefile`):**
  - Open-model `k6` `ramping-arrival-rate` scenario (`10 -> 50 -> 150 RPS`) + configurable `RATE_LIMIT_AUTH_PER_MIN`/`RATE_LIMIT_USER_PER_MIN`.
  - GitHub Actions workflow (`lint`, `unit-tests`, `integration-tests` `-race`, 5-service distroless `images` matrix, `k6` `load-test`) using commit-pinned actions.

---

## 2. Verification Passed
- `go vet ./...`, `staticcheck ./...`, `go test -short -count=1 ./...`: **Pass**.
- `go test -count=1 ./...`: **All packages pass** with isolated `testcontainers-go` DBs/Redis + `CheckBooks` cleanup verification; `TestTestcontainersMigrationsAndCheckBooksCatchesMismatch` caught injected unbalanced hold rows.
- Linux Docker `go test -race -count=1 ./...` across all packages + `testkit`: **Pass (`0` data races)**.
- `go test -fuzz=FuzzDecodeCursor -fuzztime=5s -run=^$ ./internal/wallet`: **54,335 execs**, `0` panics.
- `docker compose --profile app up -d --build --wait`: all 4 migrations exited `0`, all 5 distroless images (`35.9MB–52.6MB`) healthy, `/app -healthcheck` exit `0`, `sh` blocked (`exit 127`), `SIGTERM` flipped `wallet` `/readyz` to `503` while `/healthz` stayed `200`.
- `k6 run loadtest/transfers.js`: `4,199 / 4,199` (`100%`) `202` accepted, `0.00%` errors, `p(95)=6.92ms` (`<200ms`), `p(99)=75.18ms` (`<500ms`).

---

## 3. Where We Stand Right Now
- **Completed:** **Steps 0–8 (`8 / 10` coding steps)** — Testcontainers, fuzzing, distroless containers, `k6`, and CI complete.
- **Remaining:** `2 / 10` steps (Step 9 Webhooks/FX/Risk/Reconcile, Step 10 mTLS/Roles/RBAC/Perf/K8s/Chaos).

---

## 4. Next Plan (Step 9)
Proceed to [Step 9 — Webhooks, Multi-Currency FX, Fraud/Risk & Reconciliation](../../docs/step-09-webhooks-fx-risk-and-reconciliation.md):
1. Build `cmd/webhook` (`:8085`) with SSRF-blocking `net.Dialer.Control`, disabled redirects/proxies, Standard Webhooks HMAC-SHA256 signing, NATS pull consumers, and retry/DLQ backoff.
2. Add `internal/fx` + `000006_fx` migration (`house_fx`, `fees`, `fx_rates`, `fx_quotes`) with `math/big` directed `floor`/`ceil` rounding and 6-entry atomic `Convert`.
3. Add `internal/transfer/risk/` Redis sliding-window Lua check failing safely to `in_review`, plus `approve`/`reject` endpoints and 24h auto-reaper.
4. Add `internal/platform/job/` dedicated-conn `pg_advisory_lock` nightly `REPEATABLE READ` reconciliation (`000007_job_runs`) + formula-safe streaming CSV statements.
