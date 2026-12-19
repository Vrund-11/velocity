# Project Position — After Step 9 (Webhooks, FX, Risk & Reconciliation Complete)

Completed: `2026-12-19` · Spec: [Step 9 Spec](../../docs/step-09-webhooks-fx-risk-and-reconciliation.md) · Q&As: [Step 9 Q&As](../interview/step-09-webhooks-fx-risk-and-reconciliation.md) · Overview: [Position Home](README.md)

---

## 1. What Was Implemented in Step 9
- **Webhook Service (`cmd/webhook` `:8085`, `internal/webhook/`, `db/webhook/`):**
  - Schema `000001_init_webhooks` + `sqlc` (`webhookdb`), NATS durable pull consumers (`webhook-wallet`, `webhook-transfer`) persisting deliveries before immediate `Ack()`.
  - `ssrf.go`: `ValidateTargetURL` + `NewSSRFSafeClient` (`net.Dialer.Control` blocking loopback/private/link-local/CGNAT post-DNS, `Proxy: nil`, `ErrUseLastResponse`).
  - `sign.go`: Standard Webhooks `HMAC-SHA256` signer/verifier (`v1,<base64>`, `hmac.Equal`, `±5m` tolerance).
  - HTTP endpoints (`POST /v1/webhooks`, `GET /v1/webhooks/{id}/deliveries`, `POST /v1/webhooks/deliveries/{id}/replay`) proxied via Gateway, plus `--profile app` Compose + Prometheus target.
- **Multi-Currency FX (`internal/fx/`, `internal/wallet/fx.go`, `db/wallet/migrations/000006_fx`):**
  - Seeded `house_fx` & `fees` system accounts (`USD`, `EUR`, `GBP`, `JPY`), `fx_rates`, and `fx_quotes` (`30s` TTL).
  - Pure `math/big` directed rounding (`ceil` fees, `floor` payouts, `rate_scaled=10^10` + currency scales).
  - `QuoteFX` + `ConvertFX` over `WalletService` gRPC & Gateway `/v1/fx/*`, locking quote `FOR UPDATE` (`409` on reuse) and posting 6 balanced double-entry rows across 5 UUID-sorted locked accounts.
- **Fraud & Risk (`internal/transfer/risk/`, `db/transfer/migrations/000003_risk`):**
  - Embedded Redis `ZSET` Lua sliding-window check (`risk:vel:<user_id>`); fails safely to `in_review` (`redis_unavailable`) when Redis is unreachable.
  - Added `'in_review'` state, `risk_decisions` audit log, `POST /v1/transfers/{id}/approve` & `/reject`, and 24h `ReapExpiredReviews` reaper.
- **Reconciliation & Streaming CSV (`internal/platform/job/`, `internal/wallet/reconcile.go`, `statement.go`):**
  - `000007_job_runs` + dedicated-conn `pg_advisory_lock` leader election + `reconciliation_discrepancies` gauge + `postgres.CheckBooks`.
  - Streaming `GET /v1/wallets/{id}/statement` (`encoding/csv` with `SanitizeCSVCell` formula escaping + Gateway gRPC ownership `404` gate).

---

## 2. Verification Passed
- `go vet ./...`, `staticcheck ./...`, `go test -short -count=1 ./...`, and `go test -p 4 -count=1 ./...`: **All packages pass** (`fx`, `webhook` SSRF+HMAC+DB, `wallet` FX+reconcile+CSV, `transfer` Redis outage fail-to-review + approve/reject).
- Live 6-service E2E (`gateway`, `wallet`, `auth`, `transfer`, `notification`, `webhook`):
  - `333` cents USD->EUR FX conversion -> `fee_amount=2`, `target_amount=304` (balanced `checkBooks`).
  - CSV statement on `=CMD(1)` wallet escaped as `'=CMD(1)`, cross-tenant caller returned `404`.
  - `POST /v1/webhooks` with `http://169.254.169.254/...` blocked cleanly (`422`).
  - Transfer `150000` -> `in_review` -> `POST /approve` -> `completed`.

---

## 3. Where We Stand Right Now
- **Completed:** **Steps 0–9 (`9 / 10` coding steps)** — only the final Capstone hardening & chaos step remains!

---

## 4. Next Plan (Step 10 — Final Step)
Proceed to [Step 10 — mTLS, DB Least-Privilege, RBAC, Profiling, Kubernetes & Chaos](../../docs/step-10-security-perf-k8s-and-chaos.md):
1. Build `cmd/devca` + `internal/platform/mtls` (ECDSA CA, per-service SAN certs, dual `tls.Config` client/server verification).
2. Add `02-roles.sql` (`*_owner`/`*_app`), RBAC (`role` in JWT + `/approve`/`/reject` operator/admin gating + `audit_log`), and gateway security headers.
3. Add `pprof` + `sync.Pool` + `reports` read pool bulkhead + `CONCURRENTLY INCLUDE` index + `b.Loop` benchmark (`benchstat`).
4. Ship `deploy/kind/` & `deploy/helm/payments/` charts + `cmd/chaos` Toxiproxy GameDay verifying all **6 Money Promises**.
