# Step 9: Webhooks, Multi-Currency FX, Fraud/Risk & Reconciliation (Ep 17–20)

**Interactive Companion:** [Step 9 Position](../interactives/position/step-09-webhooks-fx-risk-and-reconciliation.md) · [Step 9 Q&As](../interactives/interview/step-09-webhooks-fx-risk-and-reconciliation.md) · [Current Standing](../interactives/position/README.md)

## Goal
Ship four core fintech subsystems: SSRF-hardened signed outbound webhooks (`cmd/webhook`), exact integer multi-currency FX (`house_fx` + `fees`), Redis sliding-window fraud/risk checks with manual `in_review`, and leader-elected nightly reconciliation with formula-safe CSV statements.

## Mental Model
- **Webhook SSRF defense:** A user can register `http://169.254.169.254/...` or a domain whose DNS swaps to `127.0.0.1` (DNS rebinding). Checking the resolved IP inside `net.Dialer.Control` right before `connect()`, plus disabling proxies and redirects, stops both.
- **Exact FX without floats:** Store ISO 4217 minor units (`USD=2`, `JPY=0`) and `rate_scaled` (`10^10`) in `BIGINT`, multiply in `math/big` with directed rounding (`floor` payouts, `ceil` fees). Because double-entry books balance **per currency**, USD->EUR writes **4 conversion entries** (bridged by `house_fx` accounts) + **2 fee entries**.
- **Risk fail-to-`review`:** Failing open during a Redis outage invites fraud drain; failing closed blocks honest customers. Routing uncertain transfers to `in_review` holds funds safely until manual approval or 24h auto-release.

## Build Spec for Antigravity

### 1. Webhook Service (`cmd/webhook`, `:8085`)
- **DB prerequisite:** Depends on `CREATE DATABASE webhook;` from Step 2 (`deploy/postgres/01-databases.sql`). If your local Postgres volume predates Step 2, run idempotently: `psql -U payments -d payments -tc "SELECT 1 FROM pg_database WHERE datname='webhook'" | grep -q 1 || psql -U payments -d payments -c "CREATE DATABASE webhook;"`.
- `db/webhook/migrations/000001_init_webhooks.up.sql` (+ `.down.sql`):
  - `webhook_endpoints(id UUID PK, user_id UUID NOT NULL, url TEXT NOT NULL, secret TEXT NOT NULL, events TEXT[] NOT NULL, enabled BOOLEAN NOT NULL DEFAULT true, created_at TIMESTAMPTZ NOT NULL DEFAULT now())`
  - `webhook_deliveries(id UUID PK, endpoint_id UUID NOT NULL REFERENCES webhook_endpoints(id), event_id UUID NOT NULL, event_type TEXT NOT NULL, payload JSONB NOT NULL, status TEXT NOT NULL CHECK (status IN ('pending','delivered','dead')), attempts INT NOT NULL DEFAULT 0, next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(), lease_until TIMESTAMPTZ, last_status INT, last_error TEXT, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), UNIQUE (endpoint_id, event_id))`
- **NATS durable pull consumers:** Two durable pull consumers (`AckExplicit`) on `TRANSFER` and `WALLET` streams resolve the owning `user_id`, match subscribed `events`, insert rows into `webhook_deliveries` (`ON CONFLICT (endpoint_id, event_id) DO NOTHING`), and `Ack()` immediately so slow external HTTP targets never block NATS.
- **Delivery worker & SSRF protection:** Claims due rows (`FOR UPDATE SKIP LOCKED` + lease), retries up to ~27h with exponential jitter before `'dead'`. Transport enforces HTTPS in `prod`, rejects URL userinfo, sets `Proxy: nil` and `CheckRedirect: http.ErrUseLastResponse`, and installs `net.Dialer.Control` blocking loopback, RFC1918 private, link-local/metadata (`169.254.0.0/16`), CGNAT (`100.64.0.0/10`), and multicast IPs **after** DNS lookup.
- **Standard Webhooks signing:** `HMAC-SHA256` over `"<msg_id>.<unix_ts>.<body>"` (`webhook-id`, `webhook-timestamp`, `webhook-signature: v1,<base64>`); include verifier helper (`hmac.Equal`, `5m` tolerance).
- Add `webhook` + `webhook-migrate` to `docker-compose.yml` (`--profile app`), `-migrate`/`-healthcheck` flags, and `webhook:8085` to `deploy/prometheus/prometheus.yml`.
- **Gateway routes (`gateway` -> `webhook:8085`, JWT auth):** `POST /v1/webhooks`, `GET /v1/webhooks/{id}/deliveries`, `POST /v1/webhooks/deliveries/{id}/replay`.

### 2. Multi-Currency FX (`internal/fx`, `internal/wallet/fx.go`)
- `db/wallet/migrations/000006_fx.up.sql` (+ `.down.sql`):
  - Seed `house_fx` (`kind = 'system'`, `name = 'house_fx'`, `normal_balance = 'debit'`) and `fees` (`kind = 'system'`, `name = 'fees'`, `normal_balance = 'credit'`) accounts for `USD`, `EUR`, `GBP`, `JPY`.
  - `fx_rates(base_currency CHAR(3), quote_currency CHAR(3), rate_scaled BIGINT NOT NULL CHECK (rate_scaled > 0), updated_at TIMESTAMPTZ NOT NULL DEFAULT now(), PRIMARY KEY (base_currency, quote_currency))` (seed dev pairs).
  - `fx_quotes(id UUID PRIMARY KEY, user_id UUID NOT NULL, from_currency CHAR(3) NOT NULL, to_currency CHAR(3) NOT NULL, rate_scaled BIGINT NOT NULL CHECK (rate_scaled > 0), fee_bps INT NOT NULL CHECK (fee_bps >= 0), expires_at TIMESTAMPTZ NOT NULL, used_at TIMESTAMPTZ)`.
- **Integer math & quote locking:** `rate_scaled` at `10^10` + ISO 4217 exponents in `math/big`; round customer payouts down (`floor`) and fees up (`ceil`, e.g., `50` bps). Quotes expire in `30s` by DB `now()`; `Convert` locks quote via `SELECT ... FOR UPDATE`, checks `used_at IS NULL AND expires_at > now()`, sets `used_at = now()`, and posts **6 balanced entries** in one tx: (1) debit user source -> credit `house_fx` source; (2) debit `house_fx` target -> credit user target; (3) debit user source -> credit `fees` source.
- **Gateway routes (`gateway` -> `wallet` gRPC `:9081`):** `POST /v1/fx/quotes`, `POST /v1/fx/convert`.

### 3. Fraud & Risk (`internal/transfer/risk/`)
- `db/transfer/migrations/000003_risk.up.sql` (+ `.down.sql`):
  - Extend `transfers.state` CHECK constraint to include `'in_review'`: `('pending','funds_held','in_review','completed','compensating','reversed','failed')`.
  - `risk_decisions(id BIGINT GENERATED ALWAYS AS IDENTITY PK, transfer_id UUID NOT NULL REFERENCES transfers(id), decision TEXT NOT NULL CHECK (decision IN ('allow','review','deny')), reasons TEXT[] NOT NULL DEFAULT '{}', created_at TIMESTAMPTZ NOT NULL DEFAULT now())`.
- Redis sliding-window velocity (`ZSET` + embedded Lua script, key `risk:vel:<user_id>`, member `<transfer_id>:<amount>`, score unix ms). **If Redis fails or times out, fail to `review`** (never fail open).
- Rules engine records every `allow`/`review`/`deny` in `risk_decisions`. On `review`, saga holds funds and parks transfer in `in_review`; background reaper auto-rejects + releases holds after `24h`.
- **Gateway routes (`gateway` -> `transfer:8083`):** `POST /v1/transfers/{id}/approve` (`Capture` -> `completed` + outbox) and `POST /v1/transfers/{id}/reject` (`compensating` -> `Release` -> `reversed` + outbox).

### 4. Reconciliation & CSV Statements (`internal/platform/job/`, `internal/wallet/reconcile.go`)
- `db/wallet/migrations/000007_job_runs.up.sql` (+ `.down.sql`):
  - `job_runs(job TEXT NOT NULL, slot TIMESTAMPTZ NOT NULL, status TEXT NOT NULL CHECK (status IN ('running','completed','failed')), discrepancies INT NOT NULL DEFAULT 0, started_at TIMESTAMPTZ NOT NULL DEFAULT now(), finished_at TIMESTAMPTZ, PRIMARY KEY (job, slot))`.
- Leader election acquires `pg_advisory_lock` on a **dedicated `*pgx.Conn`** (never from shared `pgxpool`) + `(job, slot)` fencing row.
- Nightly `REPEATABLE READ` job checks: (1) `SUM(debit) == SUM(credit)` per currency, (2) zero negative user wallets, (3) `-holds_balance == SUM(amount) WHERE status = 'held'`, (4) outbox pending age within SLA; sets `reconciliation_discrepancies` gauge.
- **Gateway route (`gateway` -> `wallet:8081`):** `GET /v1/wallets/{id}/statement?from=&to=` verifies wallet ownership (`404` on mismatch), streams `text/csv` directly without full buffering, and prefixes `'` onto cells starting with `=`, `+`, `-`, `@`, `\t`, `\r`.

## Code-Reading Checkpoints
- `cmd/webhook` & `internal/webhook/`: confirm `net.Dialer.Control` validates resolved IPv4/IPv6 CIDR blocks, redirects disabled, and NATS `Ack()` runs after DB `webhook_deliveries` insert.
- `internal/fx/`: confirm `math/big` uses integer division with explicit `floor`/`ceil` and zero `float64` casts; `Convert` sets `used_at = now()` under `FOR UPDATE`.
- `internal/transfer/risk/`: confirm Redis error path returns `review` (not `allow`) and `in_review` holds remain open until approve/reject/reaper.
- `internal/wallet/reconcile.go`: confirm `pg_advisory_lock` holds a dedicated connection and CSV sanitizer escapes leading formula characters.

## Quick Check
- `make migrate-up` on `wallet`, `transfer`, `webhook`.
- Run `USD -> EUR` FX conversion -> 6 entries balance per currency (`checkBooks` clean).
- Trigger `in_review` transfer above threshold -> funds held -> `POST /v1/transfers/{id}/approve` completes.
- Export CSV statement via `GET /v1/wallets/{id}/statement`.

## Break-It Lab
1. **SSRF multi-vector probe:** Test (a) `https://127.0.0.1:8081/healthz` and `http://169.254.169.254/latest/meta-data`, (b) DNS rebinding hostname resolving to `127.0.0.1` (`127.0.0.1.nip.io` or test resolver), and (c) external test server returning `302 Location: http://169.254.169.254/` -> all blocked before dialing internal IPs.
2. **FX directed rounding penny check:** Convert an odd fractional amount (e.g., `333` cents USD->EUR with `50` bps fee) -> customer payout rounds `floor`, fee rounds `ceil`, and `checkBooks` confirms zero penny drift across all 6 ledger entries.
3. **Redis outage fail-to-`review`:** `docker compose stop redis`, send normal transfer -> routed to `in_review` with funds held and `risk_decisions` reason `redis_unavailable`; restart Redis and approve -> completes.
4. **CSV formula injection:** Create wallet named `=CMD('calc')` or deposit description `@SUM(1,1)` and fetch `/v1/wallets/{id}/statement` -> CSV cell emits `'=CMD('calc')` / `'@SUM(1,1)`.

## Interview Prep
- **How do you stop SSRF including DNS rebinding and redirects?** Validate resolved IPs inside `net.Dialer.Control` at dial time, disable HTTP redirects (`ErrUseLastResponse`), and disable proxy env overrides.
- **Why does FX conversion write 4 conversion entries instead of 2?** Double-entry requires `debits == credits` **per currency**; `house_fx` system accounts bridge each currency leg independently.
