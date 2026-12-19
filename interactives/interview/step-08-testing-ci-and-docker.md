# Step 8 Interview Q&As — Testcontainers, Fuzzing, k6, Distroless & CI

Simple, quick-read answers for everything built in [Step 8 Spec](../../docs/step-08-testing-ci-and-docker.md) ([Position](../position/step-08-testing-ci-and-docker.md)).

---

### 1. Why run integration tests against `testcontainers-go` instead of mocks or a shared local DB?
- Mocks hide real Postgres lock ordering, constraint triggers, SQL typos, and NATS JetStream behaviors.
- Sharing one global dev DB causes parallel `go test ./...` packages to stomp on each other's rows (we literally hit a cross-package `holds` snapshot race before adopting atomic queries + isolated containers).
- Starting one ephemeral Postgres/Redis container per test package in `TestMain` (`testkit.RunMain`) keeps tests isolated and deterministic while staying fast under `-short`.

---

### 2. Why isn't HTTP `200 OK` enough verification in payment tests (`checkBooks`)?
- An endpoint can return `200`/`202` while silently losing a penny, leaving a negative balance, or drifting between `holds` rows and ledger entries.
- `testkit.RegisterCheckBooks(t, pool)` runs an MVCC `REPEATABLE READ` audit at `t.Cleanup` proving: (1) `SUM(debit) == SUM(credit)` per currency, (2) zero negative user wallets, and (3) `-holds_balance == SUM(open holds)`.

---

### 3. What is the difference between `/healthz` (liveness) and `/readyz` (readiness)?
- **`/healthz` (Liveness):** Checks only whether the Go process is alive (`200 OK`). **Never** ping Postgres or Redis here — if Postgres blips for 2 seconds, restarting healthy containers creates a cascading restart storm.
- **`/readyz` (Readiness):** Pings Postgres/dependencies AND immediately flips to `503 Service Unavailable` when `SIGTERM` arrives (`health.Manager.WaitDrain()`), holding open for `DRAIN_DELAY` (`5s`) so the load balancer drains traffic before `http.Server.Shutdown` closes sockets.

---

### 4. Why build a `-healthcheck` CLI flag into a distroless image?
- `gcr.io/distroless/static-debian12:nonroot` strips `sh`, `bash`, `curl`, and `wget` (`docker exec wallet sh` fails with exit `127`) to eliminate shell-injection attack surface and shrink images (`36–53 MB`).
- Adding `/app -healthcheck` lets the binary probe its own `127.0.0.1:<port>/readyz` using Go's `net/http` (`2s` timeout) directly in Docker `HEALTHCHECK`.

---

### 5. Why use open-model `ramping-arrival-rate` in `k6` instead of fixed VUs?
- Fixed VUs (closed-loop) wait for the server before starting the next request — if backend latency spikes, RPS drops automatically and hides tail latency (**coordinated omission**).
- `ramping-arrival-rate` (`10 -> 50 -> 150 RPS`) fires new requests on schedule regardless of response time, proving true latency SLAs under load (`0.00%` error across `4,199` transfers, `p(95)=6.92ms`, `p(99)=75.18ms`).

---

### 6. Why wrap migrations with `//go:embed` (`-migrate`)?
- Distroless containers contain only `/app` — copying loose `.sql` folders or installing a separate `migrate` binary into runtime containers adds image bloat and path bugs. Embedding `db/*/migrations/*.sql` into the binary lets `*-migrate` init containers run schema upgrades cleanly before apps boot.
