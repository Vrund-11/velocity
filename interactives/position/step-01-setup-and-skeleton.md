# Step 1 Position — Monorepo, Docker Compose & Wallet Skeleton

Completed: **Yes (`2026-12-19`)** · [Step 1 Spec](../../docs/step-01-setup-and-skeleton.md) · [Step 1 Q&As](../interview/step-01-setup-and-skeleton.md) · [Overall Position](README.md)

---

### Where We Stood Before Step 1
- `Step 0` tooling (`go1.26.7`, `sqlc`, `buf`, `migrate`, `make`, `helm`) and GitHub remote were ready, but zero Go code or containers existed.

### What Was Implemented in Step 1
- [go.mod](../../go.mod) — Initialized `github.com/vrundupadhyay/payments` on `go 1.26.7`.
- [docker-compose.yml](../../docker-compose.yml) — Healthy 3-service local stack:
  - `payments-postgres` (`postgres:17-alpine`, `:5432`, persistent `pgdata` volume)
  - `payments-redis` (`redis:8-alpine`, `:6379`, ephemeral)
  - `payments-nats` (`nats:2.11-alpine`, `:4222` client + `:8222` monitoring with `-js` JetStream enabled)
- [cmd/wallet/main.go](../../cmd/wallet/main.go) — Stdlib-only `wallet` HTTP server on `:8081` with custom `http.NewServeMux()`, `"GET /healthz"`, `ReadHeaderTimeout: 5s`, `slog` logs, and `10s` `SIGTERM` graceful shutdown.
- [cmd/wallet/main_test.go](../../cmd/wallet/main_test.go) — Unit tests for `200 /healthz`, `405` on `POST`/`DELETE`, `ReadHeaderTimeout`, and in-flight shutdown drain.
- [internal/platform/.gitkeep](../../internal/platform/.gitkeep) — Reserved shared platform folder.

### Verified Checks
- `go test -v ./cmd/wallet` → **PASS** (`TestHealthzAndMethodRouting`, `TestServerConfigAndGracefulDrain`). *(Note: `-race` requires CGO/gcc on Windows; runs inside Linux CI/Docker later.)*
- `docker compose up -d --wait` → Postgres (`pg_isready`), Redis (`PONG`), and NATS (`:8222/healthz` `{"status":"ok"}`) healthy.
- Live `:8081` Break-It checks → `GET /healthz` `200`, `POST`/`DELETE` `405 Allow=GET, HEAD`, incomplete Slowloris header closed at `5.01s`.

### What I Can Do Right Now
- Run local Postgres 17, Redis 8, and NATS JetStream (`docker compose up -d --wait`).
- Boot `cmd/wallet` (`:8081`), hit `GET /healthz`, verify method enforcement (`405`), and prove `5s` Slowloris drop + graceful shutdown.

### What Is Left After Step 1 (`9` Coding Steps Remaining)
- Next: [Step 2](../../docs/step-02-double-entry-ledger.md) — Create 5 isolated Postgres DBs + append-only double-entry ledger schema & triggers (`db/wallet/migrations/000001_init_ledger.*`) + `Makefile`.
- Remaining after Step 2: Steps `3`–`10` (API, concurrency locks, Auth/gRPC/Gateway, Outbox/Saga/Mail, OTel, CI/Docker, FX/Risk/Webhooks, mTLS/K8s/Chaos).
