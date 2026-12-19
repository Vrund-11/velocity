# Step 7: Observability (OpenTelemetry, Jaeger, Prometheus & Grafana) (Ep 14)

**Interactive Companion:** [Step 7 Position](../interactives/position/step-07-observability.md) · [Step 7 Q&As](../interactives/interview/step-07-observability.md) · [Current Standing](../interactives/position/README.md)

## Goal
Trace a single transfer across all 5 microservices—including asynchronous Postgres `transfers`/`outbox`, saga worker, and NATS hops—collect bounded-cardinality RED + business metrics in Prometheus, and visualize everything in a pre-provisioned Grafana dashboard.

## Mental Model
- **Three pillars working together:** Logs explain *what happened*, metrics measure *how often and how slow*, traces follow *one request end-to-end*. Injecting `trace_id` and `span_id` into `slog` links log lines straight to Jaeger spans.
- **Cardinality danger:** Labeling Prometheus histograms with raw URLs (`/v1/wallets/550e8400...`) creates one time series per wallet ID and OOMs Prometheus. Always label by Go `http.Request.Pattern` (`/v1/wallets/{id}`).
- **Async trace continuity:** HTTP/gRPC context ends once a row is parked in Postgres (`transfers` or `outbox`). Serializing W3C `traceparent` into `trace_context JSONB` lets background workers and NATS consumers rehydrate the parent span later.

## Build Spec for Antigravity

### 1. Docker Compose Stack, Metrics Ports & Grafana Auto-Provisioning
- Add to `docker-compose.yml`:
  - `jaeger` (`jaegertracing/all-in-one`, OTLP gRPC `:4317`, OTLP HTTP `:4318`, UI `:16686`).
  - `prometheus` (`prom/prometheus`, `:9090`), mounting `./deploy/prometheus/prometheus.yml:/etc/prometheus/prometheus.yml:ro`, plus `extra_hosts: ["host.docker.internal:host-gateway"]` for host `go run` dev targets.
  - `grafana` (`grafana/grafana`, `:3000`), mounting `./deploy/grafana/provisioning:/etc/grafana/provisioning:ro` and `./deploy/grafana/dashboards:/var/lib/grafana/dashboards:ro`.
- **`/metrics` port & endpoint convention** (scraped every `5s` by `deploy/prometheus/prometheus.yml`; never proxied publicly by `gateway`):
  - `gateway` (`METRICS_ADDR=:9080`): dedicated internal HTTP server exposing `/metrics`, `/healthz`, `/readyz` so public `:8080` never leaks metrics.
  - `wallet` (`:8081`), `auth` (`:8082`), `transfer` (`:8083`), `notification` (`:8084`): expose `GET /metrics` on their internal HTTP muxes (add `webhook` `:8085` in Step 9).
  - *Target host tip:* scrape `host.docker.internal:<port>` when running services on the host, or Docker service DNS (`gateway:9080`, `wallet:8081`, ...) when running `--profile app` in Step 8.
- **Grafana auto-provisioning configs:**
  - `deploy/grafana/provisioning/datasources/prometheus.yml`:
    ```yaml
    apiVersion: 1
    datasources:
      - name: Prometheus
        type: prometheus
        access: proxy
        url: http://prometheus:9090
        isDefault: true
        editable: false
    ```
  - `deploy/grafana/provisioning/dashboards/dashboards.yml`:
    ```yaml
    apiVersion: 1
    providers:
      - name: payments
        orgId: 1
        folder: Payments
        type: file
        disableDeletion: false
        editable: true
        options:
          path: /var/lib/grafana/dashboards
    ```
  - Dashboard file: `deploy/grafana/dashboards/payments.json`.

### 2. Tracing & Log Correlation (`internal/platform/telemetry/`, `logging/`)
- OpenTelemetry SDK setup:
  - W3C `TraceContext` + `Baggage` propagators.
  - `ParentBased(TraceIDRatioBased)` sampler (`1.0` in `dev`, `0.1` in `prod`).
  - Graceful no-op provider when `OTEL_EXPORTER_OTLP_ENDPOINT` is empty.
- Instrumentation:
  - **HTTP:** `otelhttp` + `httpx.Observe` recording `r.Pattern`, never `r.URL.Path`.
  - **gRPC:** `otelgrpc` stats handler on `wallet` server (`:9081`) and `walletclient`.
  - **Postgres:** `pgx.QueryTracer` using the `sqlc` query comment name as span name; **never** record bind parameters (protects PII/tokens).
- **Async propagation:**
  - Migrations: `db/wallet/migrations/000005_trace_context.up.sql` (adds `trace_context JSONB` to `outbox`) and `db/transfer/migrations/000002_trace_context.up.sql` (adds `trace_context JSONB` to `transfers` and `outbox`) + matching `.down.sql`.
  - Save W3C carrier map (`InjectMap(ctx)`) on insert; extract parent context (`ExtractMap`) in saga worker and `outbox.Relay`; inject into NATS `Msg.Header`; extract in `notification` pull consumer.
- Update `internal/platform/logging/` `ContextHandler` to auto-append `trace_id` and `span_id` from `trace.SpanFromContext(ctx)`.

### 3. Metrics & Dashboard (`payments.json`)
- HTTP RED metrics (`http_requests_total`, `http_request_duration_seconds` buckets) with labels `{service, method, route, status}`.
- Business & queue metrics:
  - `transfers_finished_total{state}`
  - `saga_step_retries_total{step}`
  - `outbox_pending_events{service}`
  - `outbox_oldest_age_seconds{service}`
  - `notification_dead_letters_total`
- `deploy/grafana/dashboards/payments.json` panels: RPS (`sum(rate(http_requests_total[1m])) by (service)`), 5xx error rate, P99 latency by route (`histogram_quantile(0.99, ...)`), transfers by state, saga retries, outbox lag, and DLQ total.

## Code-Reading Checkpoints
- `internal/platform/telemetry/`: confirm W3C propagator registration, no-op fallback when OTLP endpoint is unset, and carrier `InjectMap`/`ExtractMap`.
- `internal/platform/httpx/`: confirm `route` metric label uses `r.Pattern` (normalized pattern), never raw URL path.
- `internal/platform/postgres/`: confirm `QueryTracer` omits bind arguments while tagging spans with query name.
- `internal/platform/outbox/` & `internal/transfer/`: confirm `trace_context JSONB` is saved on insert and rehydrated before creating worker/NATS child spans.

## Quick Check
- Start infra (`docker compose up -d --wait`) + run all 5 Go services with `OTEL_EXPORTER_OTLP_ENDPOINT=localhost:4317`, execute a transfer -> open Jaeger (`http://localhost:16686`) and verify **one connected trace** spanning `gateway -> transfer -> saga -> wallet (Hold/Capture) -> outbox relay -> NATS -> notification -> SMTP`.
- Open Grafana (`http://localhost:3000`) -> `Payments Overview` dashboard loads automatically from provisioning with live RPS/latency/transfer panels.

## Break-It Lab
1. **Async trace gap demo:** Temporarily skip `ExtractMap` on `outbox.Relay` (or inspect what happens without `outbox.trace_context`) and send a transfer -> Jaeger splits execution into disconnected root traces (`gateway->transfer` ends at DB commit, `notification` starts an orphan trace). Re-enable `trace_context`, stop `notification` for 10s during a transfer, restart `notification` -> delayed spans still attach under the original `trace_id`.
2. **Prometheus cardinality blowup check:** Hit 20 distinct wallet UUIDs on `GET /v1/wallets/{id}`, then inspect `curl -s http://localhost:9080/metrics | grep http_requests_total` and `:8081/metrics` -> confirm only ONE route label `route="GET /v1/wallets/{id}"` exists instead of 20 per-UUID series (contrast with raw `r.URL.Path` which causes unbounded time-series growth).

## Interview Prep
- **Why label HTTP metrics by route pattern instead of raw URL path?** Raw paths embed unique UUIDs/IDs that create unbounded time-series cardinality and exhaust Prometheus memory.
- **How do you keep traces connected across Postgres queues and NATS?** Persist W3C `traceparent` inside `trace_context JSONB` on DB rows and NATS message headers, then rehydrate parent context in background workers.
