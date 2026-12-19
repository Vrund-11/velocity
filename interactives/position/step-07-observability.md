# Project Position — After Step 7 (Observability — Milestone 2 Cutoff Complete)

Completed: `2026-12-19` · Spec: [Step 7 Spec](../../docs/step-07-observability.md) · Q&As: [Step 7 Q&As](../interview/step-07-observability.md) · Overview: [Position Home](README.md)

---

## 1. What Was Implemented in Step 7
- **Docker Observability Stack (`docker-compose.yml` + `deploy/`):**
  - `jaeger` (`jaegertracing/all-in-one:1.62.0`, UI `:16686`, `${JAEGER_OTLP_GRPC_PORT:-4327}:4317`, `${JAEGER_OTLP_HTTP_PORT:-4328}:4318` avoiding Windows host `:4317` port conflict).
  - `prometheus` (`prom/prometheus:v3.2.1`, `:9090`) scraping `gateway:9080`, `wallet:8081`, `auth:8082`, `transfer:8083`, `notification:8084` every `5s` via `host.docker.internal`.
  - `grafana` (`grafana/grafana:11.6.0`, `:3000`) with auto-provisioned Prometheus datasource and `Payments Overview` dashboard (`deploy/grafana/dashboards/payments.json`).
- **Telemetry, Log Correlation & Bounded Metrics (`internal/platform/telemetry/`, `logging/`, `httpx/`, `postgres/`):**
  - `telemetry.Init` registers W3C `TraceContext` + `Baggage`, `ParentBased(TraceIDRatioBased(1.0 dev / 0.1 prod))`, OTLP HTTP exporter (`OTEL_EXPORTER_OTLP_ENDPOINT`), graceful no-op fallback when unset, Prometheus RED + business/queue/DLQ metrics (`http_requests_total`, `http_request_duration_seconds`, `transfers_finished_total`, `saga_step_retries_total`, `outbox_pending_events`, `outbox_oldest_age_seconds`, `notification_dead_letters_total`), and case-insensitive `InjectHeaders`/`ExtractHeaders` for NATS.
  - `httpx.ChainObserved` wraps HTTP servers with `otelhttp` + `Observe(service)` keying `route` strictly on `r.Pattern`.
  - `logging.ContextHandler` auto-attaches `trace_id` and `span_id` from `trace.SpanContextFromContext(ctx)`.
  - `postgres.QueryTracer` records `sqlc` query names (zero SQL bind args) and ignores rootless idle background poll queries.
- **Async Propagation Migrations & Service Wiring:**
  - `db/wallet/migrations/000005_trace_context.{up,down}.sql` + `db/transfer/migrations/000002_trace_context.{up,down}.sql` persist `trace_context JSONB` on `transfers` and `outbox`.
  - Wired `otelgrpc` on `wallet` server (`:9081`) & `walletclient`, `otelhttp` transport on `gateway` reverse proxies & `notification` `AuthClient`, `outbox.Relay` + `transfer.Worker` + `notification.Worker`, and internal `/metrics` on `gateway:9080` + `:8081`–`:8084`.

---

## 2. Verification Passed
- `go vet ./...`, `staticcheck ./...`, and `go test -count=1 ./...`: **All packages green** (including `internal/platform/telemetry` async `ExtractJSON`/`ExtractHeaders` + 20-UUID bounded-cardinality test and `holds_test.go` atomic snapshot invariant fix).
- Live 5-service E2E with `OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4328`:
  - `POST /v1/transfers` -> `state=completed`, `transfers_finished_total{state="completed"}=1`, `outbox_pending_events{service="transfer"}=0`.
  - 20 distinct `GET /v1/wallets/{id}` UUID hits -> **1** Prometheus series (`route="GET /v1/wallets/{id}"`).
  - Jaeger trace `fddfe8f334dd07084532fd075aa2b26b`: **57 spans** connected across **all 5 services** (`auth`, `gateway`, `notification`, `transfer`, `wallet`).
  - Prometheus `:9090`: all 5 targets `up`; Grafana `:3000`: `Payments Overview` loaded from provisioning.

---

## 3. Where We Stand Right Now
- **Completed:** **Steps 0–7 (`7 / 10` coding steps)** — **Milestone 2 (Microservices & Tracing Portfolio Cutoff) Complete**.
- **Remaining:** `3 / 10` steps (Step 8 Testcontainers/Fuzzing/Distroless/k6/CI, Step 9 Webhooks/FX/Risk/Reconcile, Step 10 mTLS/Roles/RBAC/Perf/K8s/Chaos).

---

## 4. Next Plan (Step 8)
Proceed to [Step 8 — Testcontainers, Fuzzing, k6, Distroless Docker & CI](../../docs/step-08-testing-ci-and-docker.md):
1. Build `internal/platform/testkit/` (`testcontainers-go` + `checkBooks`), `internal/platform/health/` (`/readyz` drain `DRAIN_DELAY` + `-healthcheck`), and `db/migrations.go` (`//go:embed` + `-migrate`).
2. Add `FuzzDecodeCursor` (`internal/wallet`), multi-stage distroless `Dockerfile` + `.dockerignore`, `--profile app` in `docker-compose.yml`, `loadtest/transfers.js` (`k6`), and `.github/workflows/ci.yml`.
3. Run Linux Docker `go test -race ./...`, `FuzzDecodeCursor`, `--profile app` health & drain tests, and `k6 run loadtest/transfers.js`.
