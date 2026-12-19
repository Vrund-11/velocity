# Step 1 Interview Q&As — Monorepo, Docker Compose & Wallet Skeleton

Back to [Step 1 Spec](../../docs/step-01-setup-and-skeleton.md) · [Current Position](../position/README.md) · [Step 1 Position](../position/step-01-setup-and-skeleton.md)

---

### Q1. Why use one `go.mod` monorepo for 6 microservices instead of 6 separate repos?
**Short Answer:** Atomic shared updates without cross-repo PR chaos.
- Updating a Protobuf contract or shared `internal/platform` package lands in **1 commit** tested across all services at once.
- Business packages stay separated under `internal/<service>/` so services still communicate strictly over HTTP, gRPC, or NATS.

### Q2. Why build a custom `http.NewServeMux()` instead of `http.ListenAndServe(":8081", nil)`?
**Short Answer:** `nil` exposes your server to global package pollution and zero timeouts.
- Passing `nil` uses Go's global `http.DefaultServeMux` — any dependency's `init()` (such as `net/http/pprof`) silently registers debug endpoints on your public port.
- Go `1.22+` `ServeMux` supports `"GET /healthz"` method patterns, automatically rejecting `POST` or `DELETE` with `405 Method Not Allowed` + `Allow: GET, HEAD`.

### Q3. Why set `ReadHeaderTimeout: 5 * time.Second` on `http.Server`?
**Short Answer:** Stops Slowloris denial-of-service attacks.
- Attackers open thousands of TCP connections and drip incomplete HTTP headers (`GET /healthz HTTP/1.1\r\nHost: ...`) without the final blank `\r\n`, starving worker sockets forever.
- `ReadHeaderTimeout` kills slow header readers cleanly at `5s` without interrupting valid large request bodies later.

### Q4. Why is `10s` graceful shutdown (`SIGTERM`) critical for payment services?
**Short Answer:** Prevents leaving clients in doubt whether money already moved.
- Killing a process mid-transfer drops the TCP socket after Postgres commits, causing callers to retry blindly.
- `signal.NotifyContext` catches `SIGINT`/`SIGTERM`, stops accepting new connections, and calls `server.Shutdown(shutdownCtx)` using a fresh `10s` background timeout so active requests finish cleanly.

### Q5. In `docker-compose.yml`, why does Postgres have a `pgdata` volume while Redis has none?
**Short Answer:** Postgres is the source of truth; Redis is an ephemeral cache.
- Financial ledger history must survive container restarts (`pgdata:/var/lib/postgresql/data`).
- Redis stores short-lived idempotency caches, rate-limit buckets, and velocity windows — our Go services fail safely to Postgres if Redis restarts empty.
