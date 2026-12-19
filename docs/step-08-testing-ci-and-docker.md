# Step 8: Testcontainers, Fuzzing, k6 Load Tests, Distroless Docker & CI (Ep 15–16)

**Interactive Companion:** [Step 8 Position](../interactives/position/step-08-testing-ci-and-docker.md) · [Step 8 Q&As](../interactives/interview/step-08-testing-ci-and-docker.md) · [Current Standing](../interactives/position/README.md)

## Goal
Run integration tests against real throwaway containers via `testcontainers-go`, verify double-entry ledger invariants automatically (`checkBooks`), fuzz cursor decoding, ship ~20–50MB distroless container images under `docker compose --profile app`, and automate CI + k6 load tests.

## Mental Model
- **Real dependencies (`testcontainers`):** Mocking Postgres/NATS hides locking races, SQL syntax errors, and JetStream semantics. `testcontainers-go` launches real Postgres 17, Redis 8, and NATS 2.11 once per package in `TestMain` (skipped only when `-short` is set).
- **Ledger invariant check (`checkBooks`):** Checking only HTTP `200` misses silent accounting bugs. Running a post-test audit asserting `SUM(debits) == SUM(credits)` per currency, zero negative user wallets, and `-holds_balance == SUM(open holds)` proves money integrity.
- **Liveness vs Readiness (`health`):** Putting DB checks inside `/healthz` triggers cascading restarts when Postgres blips. Keep `/healthz` process-only (`200`); put DB pings and graceful `DRAIN_DELAY` `503` flips inside `/readyz`.

## Build Spec for Antigravity

### 1. Testcontainers, `checkBooks` & Fuzzing (`internal/platform/testkit/`, `internal/wallet/`)
- `testkit`: start Postgres 17 (applying embedded migrations), Redis 8, and NATS 2.11 once per test package in `TestMain`; skip cleanly under `testing.Short()`.
- `Makefile` targets: `test` (`go test -short ./...`), `test-integration` (`go test ./...`), `test-race` (`go test -race ./...`).
- `checkBooks(ctx, pool)` (`t.Cleanup` verifier): asserts per currency (1) `SUM(debit) == SUM(credit)`, (2) zero negative user wallets (`kind = 'wallet'`), and (3) `-holds_balance == SUM(amount) WHERE status = 'held'`.
- Fuzz test `FuzzDecodeCursor` (`internal/wallet/`): seed valid + malformed base64, invalid UTF-8, negative integers, and oversized cursor tokens (`>1KB`); assert zero panics and bounded errors.

### 2. Probes & Embedded Migrations (`internal/platform/health/`, `db/migrations.go`)
- `internal/platform/health/`:
  - `GET /healthz`: always `200 OK` while process is alive (no external dependency checks).
  - `GET /readyz`: runs Postgres/dependency ping; flips immediately to `503 Service Unavailable` upon `SIGTERM` for `DRAIN_DELAY` (default `5s`) before calling `http.Server.Shutdown`.
  - `-healthcheck` CLI flag on all binaries: probes local `/readyz` (`2s` timeout) and exits `0`/`1` (distroless images lack `curl`/`wget`).
- Embed migrations via `//go:embed` in `db/migrations.go` and support `-migrate` (apply `up` migrations and exit `0`) on `wallet`, `auth`, `transfer`, `notification`.

### 3. Distroless Dockerfile, `--profile app`, k6 & CI
- Single `Dockerfile` (`ARG SERVICE`, `ARG VERSION`):
  - Builder (`golang:1.26-alpine`): `CGO_ENABLED=0`, `-trimpath`, `-ldflags="-s -w -X main.version=${VERSION}"`, outputs `/out/app` from `./cmd/${SERVICE}`.
  - Runtime (`gcr.io/distroless/static-debian12:nonroot`): copies `/out/app` -> `/app`, `USER nonroot:nonroot`, `ENTRYPOINT ["/app"]`.
- Strict `.dockerignore`: `*`, allowlist only `go.mod`, `go.sum`, `cmd/`, `db/`, `gen/`, `internal/` (never `secrets/`).
- **`docker-compose.yml` `--profile app` service blocks** (so `docker compose --profile app up -d --build --wait` boots cleanly):
  - Migration init services (`auth-migrate`, `wallet-migrate`, `transfer-migrate`, `notification-migrate`): `profiles: ["app"]`, `build: { context: ., dockerfile: Dockerfile, args: { SERVICE: <svc>, VERSION: ${VERSION:-dev} } }`, `command: ["-migrate"]`, `restart: "no"`, `depends_on: { postgres: { condition: service_healthy } }`.
  - Runtime services (`profiles: ["app"]`, same `build.args`, `healthcheck: { test: ["CMD", "/app", "-healthcheck"], interval: 5s, timeout: 3s, retries: 5, start_period: 5s }`):
    - `auth` (`:8082`): `DB_DSN=.../auth`, mounts `./secrets:/secrets:ro`, depends on `auth-migrate` (`service_completed_successfully`).
    - `wallet` (`:8081`, `:9081`): `DB_DSN=.../wallet`, `REDIS_ADDR=redis:6379`, `NATS_URL=nats://nats:4222`, mounts `./secrets:/secrets:ro`, depends on `wallet-migrate`, `redis`, `nats`.
    - `transfer` (`:8083`): `DB_DSN=.../transfer`, `WALLET_GRPC_ADDR=wallet:9081`, `REDIS_ADDR=redis:6379`, `NATS_URL=nats://nats:4222`, mounts `./secrets:/secrets:ro`, depends on `transfer-migrate`, `wallet` (`service_healthy`), `redis`, `nats`.
    - `notification` (`:8084`): `DB_DSN=.../notification`, `AUTH_URL=http://auth:8082`, `NATS_URL=nats://nats:4222`, `SMTP_ADDR=mailpit:1025`, depends on `notification-migrate`, `auth` (`service_healthy`), `nats`, `mailpit`.
    - `gateway` (`:8080`, `:9080`): `AUTH_URL=http://auth:8082`, `WALLET_GRPC_ADDR=wallet:9081`, `TRANSFER_URL=http://transfer:8083`, `REDIS_ADDR=redis:6379`, `METRICS_ADDR=:9080`, mounts `./secrets:/secrets:ro`, depends on `auth`, `wallet`, `transfer`, `redis`.
  - *Mount permissions & optional OTLP:* keep dev `./secrets/*.pem` readable (`0644`) for distroless UID `65532` (`nonroot`), and leave `OTEL_EXPORTER_OTLP_ENDPOINT` optional so `--profile app` works with or without Jaeger running.
- **`loadtest/transfers.js` (k6):**
  - `scenarios.transfers`: `executor: 'ramping-arrival-rate'`, `startRate: 10`, `timeUnit: '1s'`, `preAllocatedVUs: 50`, `maxVUs: 200`, `stages`: `[{ target: 50, duration: '15s' }, { target: 150, duration: '30s' }, { target: 0, duration: '10s' }]`.
  - `thresholds`: `http_req_failed: ['rate<0.01']` (`< 1%`), `http_req_duration: ['p(95)<200', 'p(99)<500']`.
  - `setup()` creates/funds a multi-user pool (e.g., `100` users so `120/min` per-user rate limit isn't tripped at 150 RPS, or overrides `RATE_LIMIT_USER_PER_MIN` in load-test Compose runs); each iteration sends `POST /v1/transfers` with unique `Idempotency-Key` and checks `202`.
- **`.github/workflows/ci.yml`** (pinned action SHAs): jobs `lint` (`go vet`, `staticcheck`, `buf lint`), `unit-tests` (`make test`), `integration-tests` (`make test-race`), matrix `images` build, and `load-test` (`k6 run loadtest/transfers.js`).

## Code-Reading Checkpoints
- `internal/platform/testkit/`: confirm single per-package container startup in `TestMain` and `checkBooks` currency-grouped SQL assertions.
- `internal/platform/health/`: confirm `SIGTERM` flips `/readyz` to `503` immediately while `/healthz` stays `200` across `DRAIN_DELAY`.
- `Dockerfile` & `.dockerignore`: confirm `CGO_ENABLED=0` static binary and `secrets/` excluded from build context.
- `loadtest/transfers.js`: confirm open-model `ramping-arrival-rate` (avoids coordinated omission) and unique per-iteration `Idempotency-Key`.

## Quick Check
- `make test-race` passes green.
- `docker compose --profile app up -d --build --wait` brings up all services healthy (`~20–50MB` images).
- `k6 run loadtest/transfers.js` clears `<1%` failures, `p(95)<200ms`, and `p(99)<500ms`.

## Break-It Lab
1. **`checkBooks` invariant catch:** Temporarily inject an unbalanced or mismatched hold row in a test case -> verify `checkBooks` fails `t.Cleanup` loudly even if HTTP returned `200`.
2. **Fuzz `FuzzDecodeCursor`:** Run `go test -fuzz=FuzzDecodeCursor -fuzztime=15s ./internal/wallet` and test malformed base64 + `>1KB` oversized tokens -> zero panics, clean `422` validation errors.
3. **Container drain mid-traffic (`/readyz` `503` vs `/healthz` `200`):** While polling `/readyz` and `/healthz` under active requests, run `docker compose kill -s SIGTERM wallet` -> `/readyz` flips to `503` immediately during `DRAIN_DELAY` (`5s`) while `/healthz` stays `200` until exit.
4. **No-shell distroless check:** Run `docker compose exec wallet sh` -> fails (no shell/utilities), while `docker compose exec wallet /app -healthcheck` exits `0`.

## Interview Prep
- **Liveness vs readiness probes?** Liveness (`/healthz`) detects wedged processes (never depends on DB); readiness (`/readyz`) gates load-balancer routing and flips to `503` during graceful drain.
- **Why open-model `ramping-arrival-rate` in k6?** Closed-loop VU tests slow down when the server stalls (coordinated omission); arrival-rate testing holds target RPS regardless of backend latency.
