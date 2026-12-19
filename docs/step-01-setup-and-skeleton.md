# Step 1: Project Setup, Docker Compose & Wallet Server Skeleton (Ep 1)

**Companions:** [Step 1 Q&As](../interactives/interview/step-01-setup-and-skeleton.md) · [Step 1 Position](../interactives/position/step-01-setup-and-skeleton.md) · [Current Position](../interactives/position/README.md)

## Goal
Initialize a clean Go `1.26+` monorepo directly at workspace root (`velocity/`) with local backing infrastructure (PostgreSQL, Redis, NATS JetStream) in Docker Compose, and build a minimal `wallet` HTTP server with `/healthz` and graceful shutdown.

## Mental Model (Plain English)
- **Why one Go module at `velocity/` root (instead of a `payments/` subfolder)?** Putting `go.mod`, `cmd/`, `internal/`, and `docker-compose.yml` directly at `velocity/` keeps code next to `docs/` and `interactives/` in one repository without nested folder duplication. All 6 services share one `go.mod` (`github.com/vrundupadhyay/payments`, `go 1.26`) so dependency versions never drift, while package boundaries (`internal/<service>/` vs `internal/platform/`) forbid cross-service business imports.
- **Why a custom `http.ServeMux` instead of `http.DefaultServeMux`?** `http.DefaultServeMux` is package-global: any imported dependency (like debug/pprof packages) can silently attach endpoints via `init()`. Creating `mux := http.NewServeMux()` keeps routing explicit and isolated.
- **Why `ReadHeaderTimeout: 5 * time.Second`?** `http.ListenAndServe` sets zero timeouts. A Slowloris client can open thousands of sockets and drip 1 HTTP header byte per minute, exhausting file descriptors. `ReadHeaderTimeout` kills slow header readers at `5s` without breaking legitimate slow file/body streams.
- **Why `10s` graceful shutdown on `SIGTERM`?** Killing a payment process mid-request leaves clients uncertain whether funds moved. `signal.NotifyContext` catches `SIGINT`/`SIGTERM`, stops accepting new connections, and calls `server.Shutdown(shutdownCtx)` so in-flight handlers finish cleanly within `10s`.

## Build Spec for Antigravity

### 1. Project & Git Setup
- Work directly inside workspace root `velocity/` (do **not** create a `payments/` subfolder). Ensure Git branch is `main` and `.gitignore` is in place from Step 0.
- Initialize Go module with standardized **Go `1.26`**:
  `go mod init github.com/vrundupadhyay/payments` and ensure `go 1.26` in `go.mod`.
- Layout:
  - `cmd/wallet/main.go` — entrypoint for wallet service (wiring + startup only).
  - `internal/platform/.gitkeep` — placeholder folder for shared platform packages.
  - `docker-compose.yml` — local backing infrastructure.

### 2. `docker-compose.yml`
Define three services:
1. **PostgreSQL (`postgres:17-alpine`)**
   - Container name: `payments-postgres`
   - Env: `POSTGRES_USER=payments`, `POSTGRES_PASSWORD=payments`, `POSTGRES_DB=payments`
   - Port: `5432:5432`
   - Named volume: `pgdata:/var/lib/postgresql/data`
   - Healthcheck: `pg_isready -U payments -d payments` every `5s`
2. **Redis (`redis:8-alpine`)**
   - Container name: `payments-redis`
   - Port: `6379:6379`
   - Healthcheck: `redis-cli ping`
   - No persistent volume (ephemeral cache/rate-limits only; Postgres is source of truth).
3. **NATS (`nats:2.11-alpine`)**
   - Container name: `payments-nats`
   - Command: `["-js", "-m", "8222"]` (JetStream persistence + HTTP monitoring)
   - Ports: `4222:4222` (clients) and `8222:8222` (monitoring)
- Declare top-level `volumes: { pgdata: {} }`.

### 3. `cmd/wallet/main.go`
Build using **only the Go standard library**:
- Logger: `slog.New(slog.NewTextHandler(os.Stdout, nil))`.
- Custom `mux := http.NewServeMux()`.
- Register `GET /healthz` (uses method+path pattern routing introduced in Go 1.22, standardized here on Go `1.26+`):
  - Log `logger.Info("health check", "remote_addr", r.RemoteAddr)`.
  - Set `Content-Type: application/json`, write `200 OK` + `{"status":"ok"}`.
- Configure `&http.Server{Addr: ":8081", Handler: mux, ReadHeaderTimeout: 5 * time.Second}`.
- **Graceful shutdown:**
  - `ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)` (`defer stop()`).
  - Run `server.ListenAndServe()` in a goroutine; ignore `http.ErrServerClosed`, log error and `os.Exit(1)` on unexpected failure.
  - Block on `<-ctx.Done()`.
  - Create `shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)` (`defer cancel()`); log `"shutting down gracefully"`, call `server.Shutdown(shutdownCtx)` (log warning if error), log `"server stopped"`.

### 4. Commit
- `chore: initial monorepo, docker compose, and wallet skeleton`

## Code-Reading Checkpoints
Inspect these exact lines after implementation:
1. `cmd/wallet/main.go`: Confirm `http.NewServeMux()` (never `http.ListenAndServe(..., nil)`), `"GET /healthz"` route string, `ReadHeaderTimeout: 5 * time.Second`, and `errors.Is(err, http.ErrServerClosed)` check in the listen goroutine.
2. `cmd/wallet/main.go`: Confirm `shutdownCtx` uses `context.Background()` (not the already-canceled `ctx`!) with a `10 * time.Second` timeout.
3. `docker-compose.yml`: Confirm `pgdata` volume exists only for Postgres (Redis is intentionally ephemeral) and NATS runs with `["-js", "-m", "8222"]`.

## Quick Check
1. `docker compose up -d --wait`
2. Verify infra:
   - `docker compose exec postgres pg_isready -U payments -d payments` → accepting connections
   - `docker compose exec redis redis-cli ping` → `PONG`
   - `curl http://localhost:8222/healthz` → `{"status":"ok"}`
3. `go run ./cmd/wallet`
4. `curl -i http://localhost:8081/healthz` → `200 OK` + `{"status":"ok"}`
5. `curl -i -X POST http://localhost:8081/healthz` → `405 Method Not Allowed`
6. Press `Ctrl+C` → logs `"shutting down gracefully"` then `"server stopped"`.

## Break-It Lab (Try to Break It)
1. **Method abuse:** Send `POST /healthz` and `DELETE /healthz` — verify Go's method-scoped `ServeMux` rejects with `405 Method Not Allowed` + `Allow: GET, HEAD`.
2. **Slowloris partial-header hang:** Open a raw TCP socket (`nc localhost 8081` or PowerShell `[System.Net.Sockets.TcpClient]::new("127.0.0.1", 8081)`), send `"GET /healthz HTTP/1.1\r\nHost: localhost\r\n"` **without** the terminating blank `\r\n`, and wait `5s`. Verify `wallet` closes the socket right at `ReadHeaderTimeout` instead of hanging forever.
3. **Mid-request `SIGTERM` drain:** Temporarily simulate a slow `3s` handler (or verify via test/scratch route), fire a `curl http://localhost:8081/...` request, and immediately send `Ctrl+C` / `SIGTERM` while it is running. Verify new connections fail fast while the active request completes with `200 OK` before `"server stopped"` prints (within the `10s` drain window; revert any scratch route after testing).

## Interview Prep
1. **Why one `go.mod` monorepo for microservices?** Shared dependency versions and atomic contract updates in one commit, while `internal/<service>` enforces network-only communication.
2. **Why graceful shutdown for payments?** Stops new accepts on `SIGTERM` and gives in-flight money requests a `10s` drain window instead of severing connections mid-commit.
3. **Why `ReadHeaderTimeout`?** Prevents Slowloris clients from holding sockets open indefinitely by trickling incomplete HTTP headers.
