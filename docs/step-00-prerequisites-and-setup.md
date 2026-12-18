# Step 0: Prerequisites, Tooling & Repo Layout

**Interactive Companions:** [Step 0 Visual Q&A](../interactives/intv/step-00-prerequisites.html) · [Step 0 Position](../interactives/position/step-00-prerequisites.html) · [Standing Dashboard](../interactives/position/index.html)

## Goal
Verify local tools, lock down the repository root and Go toolchain version, and map every microservice, port, database, and NATS stream before writing Go code in Steps 1–10.

## Current Project Status
- **Step 0 (Prerequisites, Git & GitHub):** **Done** (`go1.26.7`, all Step 0–10 CLIs installed on Windows PATH, `.gitignore` + `main` -> `https://github.com/Vrund-11/velocity.git`).
- **Code Built:** `0 / 10` coding steps built yet (no `go.mod`, SQL, or Go code exists yet; starts in Step 1).
- **Repo Root Decision:** Initialize directly at `c:\Users\vrund\OneDrive\Desktop\velocity\` instead of nesting inside a `payments/` subfolder. Keeping `go.mod`, `cmd/`, `internal/`, `db/`, `proto/`, `gen/`, and `deploy/` alongside `docs/` and `interactives/` gives one Git history, clean relative links, and zero double-folder clutter. The Go module path remains `github.com/vrundupadhyay/payments`.
- **Standardized Go Version:** **Go `1.26` (`1.26.7` installed locally)** across `go.mod`, local runs, CI, and `golang:1.26-alpine` Dockerfiles (Step 8). This unifies Go `1.22+` method-based `net/http` routing (Step 1), `1.24+` `testing.B.Loop` microbenchmarks (Step 10), and container builds without version drift.

## Mental Model (Plain English)
- **Why lock versions and layout first?** Microservices fail during setup when one step assumes `Go 1.22`, another uses `Go 1.24` `b.Loop`, and migrations expect a sibling folder. Locking `Go 1.26`, one module root, and a shared port/DB map upfront prevents broken imports and port collisions.
- **CLI vs Docker fallbacks:** Tools like `golang-migrate` and `sqlc` run natively on Windows/macOS/Linux, or inside containers when missing locally. Knowing which tools are already on `PATH` avoids false alarms.

## Windows & Cross-Platform CLI Checklist

Host status verified on this Windows workspace:
- **Installed on PATH (16 / 16):** `go` (`go1.26.7`), `git` (`2.52.0`), `gh` (`2.105.0`), `docker` (`Compose v5.8.1`; note Docker Desktop daemon must be running for compose steps), `make` (`4.4.1`), `migrate` (`v4.20.1` `-tags 'postgres'`), `sqlc` (`v1.31.1`), `buf` (`1.76.0`), `protoc-gen-go` (`v1.36.12`), `protoc-gen-go-grpc` (`1.6.2`), `grpcurl` (`v1.9.4`), `staticcheck` (`2026.2.2`), `govulncheck` (`v1.11.0`), `k6` (`v2.4.0`), `kind` (`v0.33.0`), `kubectl` (`v1.36.1`), `helm` (`v4.3.3`), `benchstat`.

| Tool | Needed By | Status on Host | Install (Windows `winget` / Go) | Install (macOS `brew` / Go) | Verify Command |
|---|---|---|---|---|---|
| `go` (`1.26.7`) | Step 1+ | **Installed** | `winget install GoLang.Go --version 1.26.7` | `brew install go` | `go version` → `go1.26.7` |
| `docker` (Compose v5.8.1) | Step 1+ | **Installed** *(start Desktop daemon before Step 1)* | Docker Desktop | Docker Desktop / OrbStack | `docker compose version` |
| `make` (`4.4.1`) | Step 2+ | **Installed** | `winget install ezwinports.make` | Xcode CLT (`make`) | `make --version` |
| `golang-migrate` (`v4.20.1`) | Step 2+ | **Installed** | `go install -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@latest` | `brew install golang-migrate` | `migrate -version` |
| `sqlc` (`v1.31.1`) | Step 3+ | **Installed** | `go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest` | `brew install sqlc` | `sqlc version` |
| `buf` (`1.76.0`) | Step 5+ | **Installed** | `winget install bufbuild.buf` | `brew install bufbuild/buf/buf` | `buf --version` |
| `protoc-gen-go` (`v1.36.12`) | Step 5+ | **Installed** | `go install google.golang.org/protobuf/cmd/protoc-gen-go@latest` | same (`go install`) | `protoc-gen-go --version` |
| `protoc-gen-go-grpc` (`1.6.2`) | Step 5+ | **Installed** | `go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest` | same (`go install`) | `protoc-gen-go-grpc --version` |
| `grpcurl` (`v1.9.4`) | Step 5+ | **Installed** | `winget install fullstorydev.grpcurl` | `brew install grpcurl` | `grpcurl -version` |
| `staticcheck` (`2026.2.2`) | Step 8+ | **Installed** | `go install honnef.co/go/tools/cmd/staticcheck@latest` | same (`go install`) | `staticcheck -version` |
| `govulncheck` (`v1.11.0`) | Step 10 | **Installed** | `go install golang.org/x/vuln/cmd/govulncheck@latest` | same (`go install`) | `govulncheck -version` |
| `k6` (`v2.4.0`) | Step 8+ | **Installed** | `winget install GrafanaLabs.k6` | `brew install k6` | `k6 version` |
| `kind` (`v0.33.0`) | Step 10 | **Installed** | `winget install Kubernetes.kind` | `brew install kind` | `kind version` |
| `kubectl` (`v1.36.1`) | Step 10 | **Installed** | Docker Desktop / `Kubernetes.kubectl` | `brew install kubectl` | `kubectl version --client` |
| `helm` (`v4.3.3`) | Step 10 | **Installed** | `winget install Helm.Helm` | `brew install helm` | `helm version` |
| `benchstat` | Step 10 | **Installed** | `go install golang.org/x/perf/cmd/benchstat@latest` | same (`go install`) | `where.exe benchstat` / `which benchstat` |

> **Windows PATH note:** `C:\Users\vrund\go\bin` is configured on User `PATH`, so all `go install` binaries (`migrate`, `sqlc`, `protoc-gen-*`, `staticcheck`, `govulncheck`, `benchstat`) resolve automatically in new shells.

## Architecture Map (All 6 Services, Infra, Ports & Streams)

### Microservices (`cmd/*`)

| Service | HTTP Port | gRPC Port | Metrics/Admin Port | Postgres DB | NATS Streams | Introduced |
|---|---|---|---|---|---|---|
| `gateway` | `:8080` (public) | — | `:9080` | — (stateless + Redis) | — | Step 5 |
| `wallet` | `:8081` (Steps 1–4) | `:9081` | `:9082` | `wallet` | Publishes `WALLET` (`wallet.events.>`) | Step 1 |
| `auth` | `:8082` | — | `:8082` | `auth` | — | Step 5 |
| `transfer` | `:8083` | — | `:8083` | `transfer` | Publishes `TRANSFER` (`transfer.events.>`) | Step 6 |
| `notification` | `:8084` | — | `:8084` | `notification` | Consumes `WALLET`, `TRANSFER` | Step 6 |
| `webhook` | `:8085` | — | `:8085` | `webhook` | Consumes `WALLET`, `TRANSFER` | Step 9 |

*(CLI utilities added in Step 10: `cmd/devca` for mTLS CA/leaf certs and `cmd/chaos` for fault-injection verification.)*

### Backing Infrastructure (`docker-compose.yml`)

| Component | Ports | Role | Step |
|---|---|---|---|
| PostgreSQL 17 (`postgres:17-alpine`) | `:5432` | Hosts 5 isolated DBs (`wallet`, `auth`, `transfer`, `notification`, `webhook`) | Step 1–2 |
| Redis 8 (`redis:8-alpine`) | `:6379` | Idempotency fast-path cache, gateway rate limiter, risk velocity window | Step 1 / 4 / 5 / 9 |
| NATS JetStream (`nats:2.11-alpine`) | `:4222`, `:8222` (HTTP) | Durable `WALLET` and `TRANSFER` event streams | Step 1 / 6 |
| Mailpit (`axllent/mailpit`) | `:1025` (SMTP), `:8025` (UI) | Local SMTP sink for notification emails | Step 6 |
| Jaeger (`jaegertracing/all-in-one`) | `:4317`, `:4318`, `:16686` (UI) | Distributed OpenTelemetry trace viewer | Step 7 |
| Prometheus + Grafana | `:9090`, `:3000` | RED/business metrics scraping + provisioned dashboards | Step 7 |

## Git & `.gitignore` Baseline
Initialize at `c:\Users\vrund\OneDrive\Desktop\velocity\` (`git init -b main`) and add `.gitignore` excluding generated keys, secrets, binaries, and local env files: `secrets/`, `bin/`, `.env`, `*.pem`, `*.key`, `coverage.out`.

## Environment Checkpoints
1. Confirm `pwd` is `...\velocity` containing `docs/` and `interactives/`.
2. Confirm `docker info` succeeds (Docker Desktop engine running).
3. Install `go` first (`1.26+`), restart shell, verify `%USERPROFILE%\go\bin` (or `$HOME/go/bin`) is on `PATH` before installing `sqlc` / `migrate` / `protoc-gen-*`.

## Quick Check
- `go version` → `go1.26+`
- `docker compose version` → Docker Compose `v2.x`
- `git status` → initialized on `main` at `velocity/`

## Break-It Lab
1. **PATH vs daemon failure check:** Run `sqlc version` (missing binary error) and stop Docker Desktop then run `docker ps` (daemon pipe/socket error) so you immediately distinguish missing-PATH failures from stopped-daemon errors during later steps.
2. **Go bin PATH check:** Run `go env GOPATH` and verify `$(go env GOPATH)/bin` appears in `$env:PATH` / `$PATH`; if missing, `go install` succeeds silently while commands still report `not found`.

## Interview Prep
- **Why standardize Go `1.26` across `go.mod`, `Dockerfile`, and CI?** Prevents compiler-feature drift (such as Go `1.22+` `ServeMux` method patterns or `1.24+` `b.Loop`) between laptop tests and distroless production builds.
- **Why keep one repo root (`velocity/`) instead of splitting docs and code?** Atomic commits bind spec updates, proto contracts, migrations, and service changes together without cross-repo synchronization overhead.
