# Step 9 Interview Q&As — Webhooks, FX, Risk & Reconciliation

Simple, quick-read answers for everything built in [Step 9 Spec](../../docs/step-09-webhooks-fx-risk-and-reconciliation.md) ([Position](../position/step-09-webhooks-fx-risk-and-reconciliation.md)).

---

### 1. How do you stop SSRF (including DNS rebinding and 302 redirects) in outbound webhooks?
- **Checking the URL string alone isn't enough** — an attacker's domain `evil.com` can pass syntax checks and swap its DNS `A` record to `127.0.0.1` or `169.254.169.254` right before TCP `connect()` (**DNS rebinding**), or return a `302 Location: http://169.254.169.254/`.
- In `internal/webhook/ssrf.go`:
  1. `ValidateTargetURL` rejects userinfo, non-HTTPS schemes (in `prod`), and literal private/metadata IPs upfront.
  2. `net.Dialer.Control` inspects the resolved `netip.Addr` **after DNS resolution and right before `connect()`**, blocking loopback, RFC1918 private, link-local (`169.254.0.0/16`), CGNAT (`100.64.0.0/10`), multicast, and unspecified IPs.
  3. `Proxy: nil` ignores proxy env hijacking and `CheckRedirect: http.ErrUseLastResponse` disables following redirects.

---

### 2. How does Standard Webhooks HMAC signing prevent tampering and replay attacks?
- `Sign` computes `HMAC-SHA256(secret, "<msg_id>.<unix_ts>.<body>")` -> `webhook-signature: v1,<base64>`.
- Including `webhook-id` and `webhook-timestamp` inside the signed payload stops an attacker from re-sending an old captured HTTP request hours later (`Verify` checks constant-time `hmac.Equal` and a `±5 minute` clock window).
- Why Ack NATS right after `INSERT INTO webhook_deliveries` instead of waiting for the customer's HTTP server? Slow customer endpoints (or 5s timeouts) must never stall NATS pull consumers for other tenants.

---

### 3. Why does converting USD → EUR write 4 conversion entries + 2 fee entries (6 total)?
- Double-entry enforces `SUM(debits) == SUM(credits)` **separately per currency** (`USD` cannot net against `EUR`).
- So `ConvertFX` uses system bridge accounts `house_fx` (one per currency) and `fees`:
  1. Debit user `USD` (`net`) -> Credit `house_fx USD` (`net`)
  2. Debit `house_fx EUR` (`target`) -> Credit user `EUR` (`target`)
  3. Debit user `USD` (`fee`) -> Credit `fees USD` (`fee`)
- All math uses `math/big` integers (`rate_scaled = 10^10` + ISO 4217 exponents): fees round **up** (`ceil`), payouts round **down** (`floor`), zero `float64` anywhere, and `SELECT ... FOR UPDATE` locks `fx_quotes` to reject replays with `409 Conflict`.

---

### 4. Why does fraud/risk fail to `in_review` during a Redis outage?
- **Failing open** (`allow` when Redis is down) lets an attacker intentionally DoS Redis and drain wallets with unlimited velocity.
- **Failing closed** (`deny` everyone) blocks honest customers over an infra blip.
- **Failing to `review`**: `risk.Engine.Evaluate` executes an atomic Redis Lua `ZSET` sliding-window script; on Redis error/timeout it returns `review` with reason `redis_unavailable`. The saga holds sender funds in `in_review` until an operator approves (`POST /approve` -> `Capture`), rejects (`POST /reject` -> `Release`), or the 24h reaper auto-releases.

---

### 5. Why must Postgres `pg_advisory_lock` run on a dedicated `*pgx.Conn` instead of `pgxpool`?
- Advisory locks are **session-bound** (tied to one underlying Postgres TCP connection).
- Running queries directly on `pgxpool` can hand different SQL statements to different pooled connections — another replica could grab the lock or your unlock could fire on the wrong socket. `job.RunAdvisoryLocked` calls `pool.Acquire(ctx)` once, holds that connection across `pg_try_advisory_lock`, `(job, slot)` fencing insert, work, and `pg_advisory_unlock`.

---

### 6. What is CSV formula injection and how do statement exports prevent it?
- Spreadsheets (Excel/Sheets) execute cells beginning with `=`, `+`, `-`, `@`, `\t`, or `\r` as formulas (e.g., a malicious wallet name `=CMD('calc')`).
- `GET /v1/wallets/{id}/statement` streams `pgx` rows directly to `csv.Writer` without buffering whole files in memory, verifies ownership via gRPC (`404` otherwise), and prefixes `'` to dangerous leading characters (`'=CMD('calc')`).
