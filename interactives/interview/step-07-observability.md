# Step 7 Interview Q&As — Observability (OpenTelemetry, Jaeger, Prometheus & Grafana)

Simple, quick-read answers for everything built in [Step 7 Spec](../../docs/step-07-observability.md) ([Position](../position/step-07-observability.md)).

---

### 1. How do logs, metrics, and traces work together when debugging a payment bug?
- **Metrics** tell you *how bad and how often* (e.g., `5xx` spiked or P99 latency jumped on `POST /v1/transfers`).
- **Logs** tell you *what happened* inside one request (`"transfer blocked"`, `"hold refused"`).
- **Traces** show the exact hop-by-hop timeline across services (`gateway -> transfer -> wallet -> outbox -> NATS -> notification -> auth`).
- Because `ContextHandler` auto-attaches `trace_id` and `span_id` from `trace.SpanFromContext(ctx)` to every `slog` JSON line, you copy a `trace_id` from a failing log line and immediately see the entire cross-service waterfall in Jaeger (`:16686`).

---

### 2. Why label HTTP metrics with `r.Pattern` instead of `r.URL.Path`?
- Raw paths like `/v1/wallets/550e8400-e29b-41d4-a716-446655440000` put an unbounded UUID inside Prometheus labels — `100,000` users = `100,000` separate time series per method/status, which can **OOM Prometheus**.
- Labeling by Go's matched `r.Pattern` (`GET /v1/wallets/{id}`, fallback `"unmatched"`) guarantees **bounded cardinality** (proved live by hitting 20 distinct wallet UUIDs and getting **1** Prometheus series).

---

### 3. Why don't distributed traces automatically survive Postgres queues and NATS?
- HTTP (`otelhttp`) and gRPC (`otelgrpc`) carry the W3C `traceparent` header over network RPCs automatically.
- Once `POST /v1/transfers` commits a `pending` row to Postgres and returns `202 Accepted`, the HTTP request `context.Context` is **dead**.
- Later, background saga workers (`ClaimDueTransfer`), `outbox.Relay`, and `notification` pull consumers start from `context.Background()`. Without saving `trace_context JSONB` (`InjectJSON` / `InjectMap`) in DB rows and injecting headers onto NATS messages, background spans break into disconnected orphan root traces.

---

### 4. What real Go/NATS gotcha did we hit with NATS trace headers?
- `nats.Header` is a **case-sensitive** `map[string][]string`, whereas Go's `propagation.HeaderCarrier(http.Header)` canonicalizes lookups (`"traceparent"` -> `"Traceparent"`).
- Because NATS decoded the header back with lowercase key `"traceparent"`, `http.Header.Get` missed it until we wrote `caseInsensitiveCarrier` (`InjectHeaders` / `ExtractHeaders`). After fixing that, a single transfer produced one **57-span connected trace** spanning all 5 services (`gateway`, `transfer`, `wallet`, `notification`, `auth`).

---

### 5. Why must `pgx.QueryTracer` never log bind args, and why skip rootless queries?
- **Security/PII:** SQL bind parameters carry user emails, passwords/hashes, amounts, and PII — span attributes in `QueryTracer` record only the `sqlc` query name (`-- name: HoldFunds`) and `db.system.name="postgresql"`, **never** `data.Args`.
- **Signal-to-noise:** Background tickers (`ClaimDueTransfer` every `150ms`, `outbox.Relay` every `500ms`) poll when idle; skipping `TraceQueryStart` when `!trace.SpanFromContext(ctx).SpanContext().IsValid()` avoids flooding Jaeger with thousands of 1-span idle poll traces.

---

### 6. Why expose Gateway's `/metrics` on a separate port (`:9080`) instead of `:8080`?
- `:8080` is the public API edge; exposing `/metrics` there leaks internal route counts, error rates, and service topology to callers (unless blocked manually at every proxy). Binding internal `/metrics`, `/healthz`, and `/readyz` on `:9080` keeps Prometheus scraping internal-only.

---

### 7. Why use `ParentBased(TraceIDRatioBased(ratio))` sampling?
- In `dev`, `1.0` (100%) lets you inspect every single request in Jaeger.
- In `prod`, tracing `100%` costs too much CPU/storage, so root spans sample at `0.1` (10%). `ParentBased` ensures downstream services (`transfer`, `wallet`, `notification`, `auth`) **honor the upstream `traceparent` sampling bit (`-01` or `-00`)** instead of randomly dropping half of a traced transfer mid-flight.
