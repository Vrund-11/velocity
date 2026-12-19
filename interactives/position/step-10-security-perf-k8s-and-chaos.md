# Project Position — After Step 10 (Capstone Complete — `10 / 10`)

Completed: `2026-12-19` · Spec: [Step 10 Spec](../../docs/step-10-security-perf-k8s-and-chaos.md) · Q&As: [Step 10 Q&As](../interview/step-10-security-perf-k8s-and-chaos.md) · Overview: [Position Home](README.md)

---

## 1. What Was Implemented in Step 10
- **Zero-Trust Security, DB Roles & RBAC:**
  - `internal/platform/mtls/` + `cmd/devca/`: ECDSA P-256 CA + per-service TLS 1.3 leaf certs with DNS & SPIFFE URI SANs and peer allowlists.
  - `deploy/postgres/02-roles.sql` + immutable `audit_log` migrations (`db/wallet/migrations/000008_audit_log`, `db/transfer/migrations/000004_audit_log`): least-privilege `*_owner` (migrations) vs `*_app` (`REVOKE UPDATE, DELETE` on `transactions`, `entries`, `audit_log`), writing `audit_log` atomically inside `ReviewTransfer` and `ConvertFX` transactions.
  - `db/auth/migrations/000002_user_roles` + `authn.RequireRole("reviewer")`: embeds `roles` in Ed25519 JWTs and blocks non-reviewers (`403`) on `/approve` & `/reject`.
  - Gateway `SecurityHeaders()` (`Strict-Transport-Security`, `Content-Security-Policy`, `X-Content-Type-Options`, `X-Frame-Options`) + sanitized proxy `ErrorHandler` scrubbing internal hosts/IPs.
- **Performance Tuning & Bulkheads:**
  - `gateway.ProxyBufferPool` (`sync.Pool` `*[]byte` 32KiB) + Go `b.Loop()` benchmark (`~46.2 KB/op -> ~13.4 KB/op`).
  - `postgres.NewReportsPool` (`max 4` conns, `statement_timeout=5000ms`) + `ObservePoolStats` Prometheus gauges (`pgxpool_wait_count`, `pgxpool_wait_duration_seconds`, `pgxpool_acquired_conns`) + optional `OPS_ADDR` mTLS-guarded `net/http/pprof`.
  - `db/wallet/migrations/000009_entries_covering_index` (`CREATE INDEX CONCURRENTLY ... INCLUDE`), keyset statement `?cursor=`, and `loadtest/history.sql` (1M-row generator).
- **Kubernetes & Chaos Engineering:**
  - `deploy/kind/cluster.yaml` + `deploy/helm/payments/` chart (`initContainers -migrate` as `*_owner`, main containers as `*_app` non-root read-only rootfs, headless `wallet-grpc`, `MaxConnectionAge: 30s`, `NodePort: 30080`, `PDB`, `HPA`, `NetworkPolicy`).
  - `deploy/chaos/toxiproxy.json` + `--profile chaos` Toxiproxy + `chaos/gameday.sh` + `cmd/chaos/` asserting all **6 Money Promises**.
  - `.github/workflows/ci.yml`: added `go mod verify` and `govulncheck`.

---

## 2. Verification Passed
- `helm lint deploy/helm/payments` + `helm template`: **0 errors**.
- `go mod verify`: **all modules verified**; upgraded `github.com/klauspost/compress` to `v1.21.0`; `govulncheck ./...` flagged only local `go1.26.7` stdlib CVEs fixed in `go1.26.12`.
- `go vet ./...`, `staticcheck ./...`, `go test -p 4 -count=1 ./...` (including `mtls` handshake allowlist test and `gateway` security headers / error scrub / `403`->`200` RBAC + `audit_log` test): **Pass**.
- `wallet_app` / `transfer_app` `DELETE FROM entries` / `DELETE FROM audit_log`: **permission denied (`exit 1`)** by Postgres before triggers.
- Live Toxiproxy GameDay (`cmd/chaos -faults chaos/gameday.sh`): `977` accepted transfers across latency, gRPC timeouts, `SIGKILL wallet`, `SIGKILL transfer`, 10s NATS outage, and Postgres restart -> **ALL 6 MONEY PROMISES VERIFIED GREEN**.

---

## 3. Where We Stand Right Now
- **Completed:** **All `10 / 10` coding steps (`Step 0`–`Step 10`) complete and verified!**
- **Repository:** Cleanly tested, documented in `interactives/` (`11` position + `11` interview MDs), and pushed to `origin/main`.
