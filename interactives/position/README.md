# Current Project Position — Velocity Go Payments

Updated after: **Step 0 Complete** (`2026-12-19`) · [Step 0 Position](step-00-prerequisites.md) · [Step 0 Q&As](../interview/step-00-prerequisites.md) · [Docs Roadmap](../../docs/README.md)

---

## 1. Where We Stand Right Now
- **Completed:** **Step 0** (Prerequisites, Tooling, `.gitignore`, Git `main`, GitHub remote).
- **Coding Progress:** **`0 / 10`** Go/Docker steps built yet.
- **Git & GitHub:** Connected on branch `main` → `https://github.com/Vrund-11/velocity.git`.
- **Host Readiness:** All `18` CLI tools installed and verified on Windows `PATH` (`go1.26.7`, `sqlc v1.31.1`, `buf 1.76.0`, `migrate v4.20.1`, `grpcurl v1.9.4`, `helm v4.3.3`, `make 4.4.1`, `docker compose v5.8.1`, `k6 v2.4.0`, `kind v0.33.0`, `kubectl v1.36.1`, etc.).
- **Blocker Before Step 1:** Docker Desktop Linux engine is currently stopped (`docker info` pipe not found). Start Docker Desktop before running Step 1 `docker compose up`.

---

## 2. What Has Been Implemented So Far
- `docs/` — Full curriculum specs + Quick Checks + Break-It labs (`README.md`, `step-00` .. `step-10`).
- `.gitignore` — Ignores `secrets/`, `.env*`, `*.pem`, `*.key`, `bin/`, `dist/`, `coverage.out`, `*.exe`, `*.test`.
- **Toolchain & Git Baseline:** Go `1.26.7` + all Go codegen/lint binaries (`C:\Users\vrund\go\bin` added to User `PATH`), `git init -b main`, pushed to `Vrund-11/velocity`.
- `interactives/interview/` — Step 0 Q&A quick sheet (`step-00-prerequisites.md`).
- `interactives/position/` — Live position & Step 0 breakdown (`README.md`, `step-00-prerequisites.md`).

---

## 3. What Is Left (Steps 1–10)
| Phase | Steps | Status | What Remains to Build |
|---|---|---|---|
| **Milestone 1: Money-Safe Core** | Steps `1`–`4` | **Not started** | `go.mod`, `docker-compose.yml`, `cmd/wallet` (`:8081`), 5 isolated DBs + double-entry ledger triggers, `sqlc` + `pgx`, wallet REST API, `Read Committed` UUID lock transfers, Postgres + Redis idempotency |
| **Milestone 2: Microservices & Tracing** *(Portfolio Cutoff)* | Steps `5`–`7` | **Not started** | `cmd/auth` (`:8082`, Argon2id + Ed25519 JWT + refresh families), Protobuf/gRPC (`:9081`), `cmd/gateway` (`:8080`, Lua rate limit), NATS outbox + `cmd/transfer` (`:8083`) Hold/Capture saga + `cmd/notification` (`:8084`, Mailpit + DLQ), OpenTelemetry + Jaeger + Prometheus + Grafana |
| **Milestone 3: Production, Scale & Chaos** | Steps `8`–`10` | **Not started** | Testcontainers + `checkBooks` + fuzz + distroless Docker + k6 + CI, `cmd/webhook` (`:8085`, SSRF defense) + 4+2 FX + risk fail-to-review + reconciliation/CSV, `devca` ECDSA mTLS + DB roles + RBAC + bulkheads + Helm/`kind` + Toxiproxy chaos 6 promises |

*(Zero Go files, SQL migrations, Dockerfiles, or containers exist on disk yet.)*

---

## 4. What the Plan Is
1. Build **one step at a time** strictly following [docs/README.md](../../docs/README.md).
2. After implementing each step, pass its **Quick Check** AND **Break-It Lab** before moving on.
3. After every green step:
   - Write short, simple Q&As in `interactives/interview/step-0N-*.md`.
   - Write `interactives/position/step-0N-*.md` + update this `interactives/position/README.md`.
   - Commit and push cleanly to `origin/main`.
4. Pause for deep review after **Milestone 1 (Step 4)** and **Milestone 2 (Step 7)**.

---

## 5. What We Have To Do Next (Step 1 Action Plan)
To achieve **Step 1 (`Project Setup, Docker Compose & Wallet HTTP Skeleton`)**:
1. **Start Docker Desktop** so the Linux engine pipe (`docker info`) responds cleanly.
2. Run `go mod init github.com/vrundupadhyay/payments` at repo root.
3. Create `docker-compose.yml` for `postgres:17-alpine` (`:5432`), `redis:8-alpine` (`:6379`), and `nats:2.11-alpine` (`:4222`, `:8222`) with healthchecks + volumes.
4. Create `cmd/wallet/main.go` serving `GET /healthz` on `:8081` with custom `http.NewServeMux()`, `ReadHeaderTimeout: 5s`, `slog` logging, and `10s` graceful shutdown.
5. Pass Step 1 Quick Check & Break-It Lab (`405` on `POST /healthz`, Slowloris 5s timeout, `Ctrl+C` drain), generate Step 1 `interview/` + `position/` MDs, and push to GitHub.
