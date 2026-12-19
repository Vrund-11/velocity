# Step 10 Interview Q&As — Security, Performance, Kubernetes & Chaos

Simple, quick-read answers for everything built in [Step 10 Spec](../../docs/step-10-security-perf-k8s-and-chaos.md) ([Position](../position/step-10-security-perf-k8s-and-chaos.md)).

---

### 1. How does internal mTLS with SAN peer allowlists enforce zero-trust?
- Network reachability inside a cluster shouldn't automatically grant permission — a compromised `wallet` pod has no business calling `auth`'s internal user endpoint or faking `transfer` calls to `wallet.Hold`.
- `cmd/devca` generates an ECDSA P-256 root CA and leaf certs with DNS (`wallet`), K8s DNS (`wallet.payments.svc.cluster.local`), and SPIFFE URI SANs (`spiffe://velocity/ns/payments/sa/wallet`).
- `mtls.ServerTLSConfig` requires **TLS 1.3 minimum**, `RequireAndVerifyClientCert`, and custom `VerifyPeerCertificate` checking explicit service allowlists (e.g., `auth` internal endpoint allows `notification` and `gateway`, rejecting `wallet`'s valid CA cert at handshake).

---

### 2. Why separate Postgres `*_owner` and `*_app` database roles?
- Running runtime queries as the table owner lets any SQL-injection or bug run `ALTER TABLE` or `DELETE FROM entries` (disabling triggers!).
- `deploy/postgres/02-roles.sql` gives `*_owner` schema ownership (`initContainers` running `/app -migrate`) and restricts `*_app` runtime connections by revoking `UPDATE, DELETE` on immutable tables (`transactions`, `entries`, `audit_log`) — so Postgres blocks tampering before triggers even execute.

---

### 3. Why set `MaxConnectionAge: 30s` on gRPC servers in Kubernetes with headless Services?
- HTTP/2 multiplexes all gRPC RPCs onto one long-lived TCP socket. If you scale `wallet` from `1 -> 3` pods, existing clients stay pinned to pod #1 and newly scaled pods receive **0% of RPCs**.
- Pairing a Kubernetes headless Service (`clusterIP: None`, returning all pod A records) with server `keepalive.ServerParameters{MaxConnectionAge: 30s}` tells the server to gracefully send `GOAWAY` every ~30s, forcing clients to reconnect and re-resolve DNS across all pods.

---

### 4. How do connection pool bulkheads and `CONCURRENTLY` indexes protect payment latency?
- **Pool bulkhead (`NewReportsPool`):** Heavy reconciliation jobs and CSV statement exports run on a dedicated `max 4`-connection pool with `statement_timeout=5000ms` (`5s`), so analytical scans can never exhaust connections reserved for live wallet transfers.
- **`CREATE INDEX CONCURRENTLY ... INCLUDE`:** Builds covering statement index `(account_id, created_at DESC, id DESC) INCLUDE (direction, amount)` outside a transaction (`-- migrate:no-transaction`) so Postgres doesn't take an `ACCESS EXCLUSIVE` write lock on `entries` during deployment, while enabling index-only scans for statements.

---

### 5. Why use `sync.Pool` of `*[]byte` instead of `[]byte` in HTTP proxies?
- Storing `[]byte` directly in `sync.Pool` allocates a 24-byte slice header box on every `Put` (`SA6002` caught by `staticcheck`). Pooling `*[]byte` 32KiB buffers in `gateway.ProxyBufferPool` dropped reverse-proxy allocations from `~46.2 KB/op` (`NoPool`) down to `~13.4 KB/op` (`SyncPool`, measured via `go test -bench` using Go 1.26 `b.Loop()`).

---

### 6. How does Toxiproxy chaos GameDay prove real money safety?
- Testing only the happy path hides stuck sagas, duplicate rows on retry, or half-applied debits during pod crashes.
- Under `977` accepted concurrent transfers injected with `+300ms` Toxiproxy latency, gRPC timeouts, `SIGKILL wallet`, `SIGKILL transfer`, a 10s NATS outage, and a Postgres restart, `cmd/chaos` verified all **6 Money Promises**: exact 1:1 `Idempotency-Key` rows, `0` stuck sagas, `-holds_balance == SUM(open holds)`, exact cent balances across every user wallet, `0` pending outbox rows, and `0` reconciliation discrepancies.
