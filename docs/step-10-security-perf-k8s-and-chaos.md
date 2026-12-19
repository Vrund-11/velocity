# Step 10: Security Hardening, Performance, Kubernetes & Chaos Testing (Ep 21–24)

**Interactive Companion:** [Step 10 Position](../interactives/position/step-10-security-perf-k8s-and-chaos.md) · [Step 10 Q&As](../interactives/interview/step-10-security-perf-k8s-and-chaos.md) · [Current Standing](../interactives/position/README.md)

## Goal
Lock down service-to-service RPCs with mTLS and least-privilege Postgres roles, tune hotspots under 1M-row load, deploy all 6 microservices + backing infra to Kubernetes via Helm, and prove all 6 money safety promises survive live chaos fault injection.

## Mental Model
- **Zero-trust internal mTLS:** Inside a cluster, network reachability should not grant trust. Issuing per-service certs from `devca` and enforcing SAN peer allowlists blocks compromised pods from impersonating `transfer` to `wallet.Hold`.
- **gRPC `MaxConnectionAge` in K8s:** Because HTTP/2 multiplexes RPCs over one TCP socket, newly scaled pods get 0% traffic from old clients unless servers periodically close aged connections (`MaxConnectionAge: 30s`) to force DNS re-resolution.
- **Connection pool bulkheads:** Heavy reconciliation/statement scans on the main `pgxpool` starve live transfers. Isolating reporting onto a dedicated smaller `reports` pool protects payment latency.

## Build Spec for Antigravity

### 1. Security Hardening, DB Roles & RBAC
- **Internal mTLS (`internal/platform/mtls/`, `cmd/devca/`):**
  - `cmd/devca` generates an ECDSA P-256 root CA + per-service leaf certs (`gateway`, `wallet`, `auth`, `transfer`, `notification`, `webhook`, `ops`) with DNS/URI SANs.
  - Enforce TLS 1.3 + `RequireAndVerifyClientCert` + SAN peer allowlists: `gateway -> WalletService/auth/transfer/webhook`, `transfer -> HoldService`, `notification -> auth (/internal/users/*)`, `ops -> review/reports/pprof`.
- **Least-privilege DB roles (`deploy/postgres/02-roles.sql`):**
  - Create `<svc>_owner` (runs `-migrate` only) and `<svc>_app` (runtime least privilege) for `wallet`, `auth`, `transfer`, `notification`, `webhook`.
  - Set `ALTER DEFAULT PRIVILEGES FOR ROLE <svc>_owner IN SCHEMA public` granting `SELECT, INSERT, UPDATE, DELETE` on tables and `USAGE, SELECT` on sequences to `<svc>_app`.
  - Explicitly `REVOKE UPDATE, DELETE ON transactions, entries, audit_log FROM wallet_app;` and `REVOKE UPDATE, DELETE ON audit_log FROM transfer_app;` (run both in `02-roles.sql` when tables exist and guarded inside Step 10 migrations so fresh K8s init and existing local volumes both enforce immutability).
- **RBAC & Immutable `audit_log`:**
  - `db/auth/migrations/000002_user_roles.up.sql`: `ALTER TABLE users ADD COLUMN roles TEXT[] NOT NULL DEFAULT '{user}';`; embed `roles` in Ed25519 JWT; guard `POST /v1/transfers/{id}/approve|reject` with `RequireRole("reviewer")` (`403` otherwise).
  - `db/wallet/migrations/000008_audit_log.up.sql` & `db/transfer/migrations/000004_audit_log.up.sql`:
    ```sql
    CREATE TABLE audit_log (
      id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
      actor_id UUID NOT NULL,
      action TEXT NOT NULL,
      target_id UUID NOT NULL,
      metadata JSONB NOT NULL DEFAULT '{}',
      created_at TIMESTAMPTZ NOT NULL DEFAULT now()
    );
    ```
    Attach append-only `BEFORE UPDATE OR DELETE` trigger + `REVOKE UPDATE, DELETE`; write `audit_log` inside the **same tx** as approvals/rejections/freezes.
- **Headers & Supply Chain:** add `Strict-Transport-Security`, `Content-Security-Policy`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY` at `gateway`; scrub internal host/IPs from error responses; run `govulncheck ./...` and `go mod verify` in CI.

### 2. Performance Tuning (`pprof`, 1M-Row Benchmark, Bulkheads)
- Mount `net/http/pprof` behind `ops`-allowlisted mTLS listener only.
- `loadtest/history.sql`: seeds `1,000,000` historical `entries` rows.
- Add `sync.Pool` byte-slice buffer pool to `gateway` reverse proxy; benchmark via `b.Loop()` (Go 1.24+) + `benchstat`.
- `db/wallet/migrations/000009_entries_covering_index.up.sql` (`-- migrate:no-transaction` so `CREATE INDEX CONCURRENTLY idx_entries_account_time ON entries (account_id, created_at DESC, id DESC) INCLUDE (direction, amount)` runs outside `BEGIN/COMMIT`) + keyset pagination in CSV statements.
- Export `pgxpool` wait metrics and split `reports` pool (`max 4` conns) from `main` pool (**bulkhead**).

### 3. Kubernetes (`deploy/kind/`, `deploy/helm/payments/`)
- **`deploy/kind/cluster.yaml`:** 3-node `kind` cluster (`1` `control-plane` with `extraPortMappings` `containerPort: 30080 -> hostPort: 8080`, `2` `worker` nodes); load local images with `kind load docker-image`.
- **`deploy/helm/payments/` (`Chart.yaml`, `values.yaml`, `templates/`):**
  - Backing infra manifests for `kind`: `postgres` (with 5 DBs + `02-roles.sql`), `redis`, `nats` (`-js -m 8222`), `mailpit`.
  - Deployments for all 6 Go services: `initContainers` runs `/app -migrate` with `<svc>_owner` DSN (`wallet`, `auth`, `transfer`, `notification`, `webhook`), main container runs `/app` with `<svc>_app` DSN (`readOnlyRootFilesystem: true`, `runAsNonRoot: true`), mounting mTLS certs + Ed25519 keys from K8s Secrets.
  - Services & policies: `gateway` (`NodePort: 30080`), headless `wallet-grpc` (`clusterIP: None`, `:9081`, paired with `MaxConnectionAge: 30s`), `startupProbe`, `readinessProbe` (`/readyz`), `livenessProbe` (`/healthz`), `PodDisruptionBudget`, `NetworkPolicy` (default-deny + explicit ingress; note `kind` default `kindnet` does not enforce NetworkPolicy without Calico/Cilium), and `HPA` scaling `wallet`.
  - Verify zero-downtime `helm upgrade --install` + `helm rollback` during live k6 traffic.

### 4. Chaos Engineering (`cmd/chaos/`, `deploy/chaos/toxiproxy.json`, `chaos/gameday.sh`)
- `Makefile` `chaos-up` (`docker compose --profile app --profile chaos up -d --build --wait`) starts `shopify/toxiproxy` (`:8474`) proxying `gateway -> transfer` (`:18083`) and `transfer -> wallet` gRPC (`:19081`).
- **`chaos/gameday.sh` schedule** (while `cmd/chaos` drives concurrent deposits/transfers):
  - `T+10s`: Toxiproxy `+300ms` latency (`jitter: 100ms`) on `transfer` & `wallet-grpc`.
  - `T+20s`: Toxiproxy `timeout` toxic on `wallet-grpc` for `5s`, then clear.
  - `T+30s`: `docker compose kill -s SIGKILL wallet`, wait `5s`, restart `wallet`.
  - `T+45s`: `docker compose kill -s SIGKILL transfer`, wait `5s`, restart `transfer`.
  - `T+60s`: `docker compose stop nats` for `10s`, restart `nats`.
  - `T+75s`: `docker compose restart postgres`, heal all toxics, allow `20s` convergence; `cmd/chaos` asserts **6 money promises**: (1) exact 1 transfer per accepted `Idempotency-Key`, (2) zero sagas stuck in `pending`/`funds_held`/`compensating`, (3) `-holds_balance == SUM(open held + in_review holds)`, (4) exact cent wallet balances (`deposits - sent + received`), (5) outboxes drained + NATS caught up, (6) nightly reconciliation `0` discrepancies.

## Code-Reading Checkpoints
- `internal/platform/mtls/`: confirm TLS 1.3 minimum, `RequireAndVerifyClientCert`, and explicit SAN peer allowlist verification.
- `deploy/postgres/02-roles.sql` & `audit_log` migrations: confirm `*_app` cannot `UPDATE`/`DELETE` `transactions`, `entries`, or `audit_log`.
- `deploy/helm/payments/templates/`: confirm `initContainer -migrate` uses `*_owner`, main container uses `*_app`, and `wallet-grpc` uses headless `clusterIP: None`.
- `cmd/chaos/` & `chaos/gameday.sh`: confirm every promise checks persisted database invariants, not just HTTP status codes.

## Quick Check
- `make chaos-up && go run ./cmd/chaos -faults chaos/gameday.sh` -> all 6 money promises pass green.
- `helm upgrade --install` + `helm rollback` on `kind` under k6 load -> zero `5xx` responses.

## Break-It Lab
1. **Unauthorized mTLS peer:** Call `auth` `/internal/users/*` presenting `wallet`'s client cert -> TLS/SAN allowlist rejects handshake.
2. **DB role tampering (`*_app`):** Connect as `wallet_app` and run `DELETE FROM entries` (or `UPDATE audit_log ...`) -> Postgres denies permission before triggers even fire.
3. **RBAC bypass (`403`):** Call `POST /v1/transfers/{id}/approve` with standard `{user}` JWT -> `403 Forbidden`; retry with `{user, reviewer}` JWT -> succeeds and writes `audit_log` atomically.
4. **gRPC scaling hotspot:** Scale `wallet` `1 -> 3` pods in `kind` under load without `MaxConnectionAge` -> new pods get `0%` RPCs from existing clients; re-enable `MaxConnectionAge: 30s` + headless DNS -> load balances within `30s`.
5. **Live GameDay chaos:** Run `chaos/gameday.sh` under `cmd/chaos` traffic -> verify all 6 money promises hold after full recovery.

## Interview Prep
- **Why `MaxConnectionAge` on gRPC servers in Kubernetes?** HTTP/2 pins RPCs onto one persistent TCP socket; aging connections periodically forces clients to re-resolve headless DNS across newly scaled pods.
- **How do connection pool bulkheads protect payments?** Isolating slow reporting/reconciliation queries on a separate `reports` pool stops analytical spikes from exhausting connections needed for live transfers.
