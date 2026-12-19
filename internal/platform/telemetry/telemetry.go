package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

var (
	metricsOnce sync.Once

	httpRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Total HTTP requests processed, labeled by service, method, route pattern, and status.",
		},
		[]string{"service", "method", "route", "status"},
	)

	httpRequestDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "HTTP request latency histogram in seconds.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"service", "method", "route", "status"},
	)

	transfersFinishedTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "transfers_finished_total",
			Help: "Total completed or terminal transfers by final state.",
		},
		[]string{"state"},
	)

	sagaStepRetriesTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "saga_step_retries_total",
			Help: "Total transfer saga step retries scheduled due to transient errors.",
		},
		[]string{"step"},
	)

	outboxPendingEvents = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "outbox_pending_events",
			Help: "Number of unpublished events waiting in the transactional outbox.",
		},
		[]string{"service"},
	)

	outboxOldestAgeSeconds = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "outbox_oldest_age_seconds",
			Help: "Age in seconds of the oldest unpublished outbox row.",
		},
		[]string{"service"},
	)

	notificationDeadLettersTotal = prometheus.NewCounter(
		prometheus.CounterOpts{
			Name: "notification_dead_letters_total",
			Help: "Total events routed to notification dead_letters.",
		},
	)

	reconciliationDiscrepancies = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "reconciliation_discrepancies",
			Help: "Number of ledger or outbox discrepancies found by the latest reconciliation run.",
		},
	)

	pgxpoolWaitCount = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "pgxpool_wait_count",
			Help: "Cumulative number of pool waits recorded by pgxpool.",
		},
		[]string{"service", "pool"},
	)

	pgxpoolWaitDurationSeconds = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "pgxpool_wait_duration_seconds",
			Help: "Cumulative seconds waiting for a connection from pgxpool.",
		},
		[]string{"service", "pool"},
	)

	pgxpoolAcquiredConns = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "pgxpool_acquired_conns",
			Help: "Current number of acquired connections in pgxpool.",
		},
		[]string{"service", "pool"},
	)
)

func ensureMetricsRegistered() {
	metricsOnce.Do(func() {
		prometheus.MustRegister(
			httpRequestsTotal,
			httpRequestDurationSeconds,
			transfersFinishedTotal,
			sagaStepRetriesTotal,
			outboxPendingEvents,
			outboxOldestAgeSeconds,
			notificationDeadLettersTotal,
			reconciliationDiscrepancies,
			pgxpoolWaitCount,
			pgxpoolWaitDurationSeconds,
			pgxpoolAcquiredConns,
		)
	})
}

// Init configures W3C propagation, Prometheus metrics, and an OTLP/HTTP tracer provider.
// When endpoint is empty it registers a no-op tracer provider safely.
func Init(ctx context.Context, service, env, endpoint string) (func(context.Context) error, error) {
	ensureMetricsRegistered()
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		fmt.Fprintf(os.Stderr, "otel error (%s): %v\n", service, err)
	}))
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	ep := strings.TrimSpace(endpoint)
	if ep == "" {
		otel.SetTracerProvider(noop.NewTracerProvider())
		return func(context.Context) error { return nil }, nil
	}

	opts := []otlptracehttp.Option{}
	if strings.HasPrefix(ep, "https://") {
		opts = append(opts, otlptracehttp.WithEndpoint(strings.TrimPrefix(ep, "https://")))
	} else {
		ep = strings.TrimPrefix(ep, "http://")
		opts = append(opts, otlptracehttp.WithEndpoint(ep), otlptracehttp.WithInsecure())
	}

	exp, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		return nil, err
	}

	ratio := 1.0
	if env == "prod" {
		ratio = 0.1
	}

	res := resource.NewSchemaless(
		semconv.ServiceName(service),
		attribute.String("deployment.environment.name", env),
	)

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))),
	)
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}

// Tracer returns an OpenTelemetry tracer scoped to name.
func Tracer(name string) trace.Tracer {
	return otel.Tracer(name)
}

// InjectMap serializes W3C trace context from ctx into a string map.
func InjectMap(ctx context.Context) map[string]string {
	m := map[string]string{}
	otel.GetTextMapPropagator().Inject(ctx, propagation.MapCarrier(m))
	if len(m) == 0 {
		return nil
	}
	return m
}

// ExtractMap restores W3C trace context from m into ctx.
func ExtractMap(ctx context.Context, m map[string]string) context.Context {
	if len(m) == 0 {
		return ctx
	}
	return otel.GetTextMapPropagator().Extract(ctx, propagation.MapCarrier(m))
}

// InjectJSON serializes W3C trace context from ctx into JSONB-ready bytes (or nil if empty).
func InjectJSON(ctx context.Context) []byte {
	m := InjectMap(ctx)
	if len(m) == 0 {
		return nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return b
}

// ExtractJSON restores W3C trace context from raw JSON bytes into ctx.
func ExtractJSON(ctx context.Context, raw []byte) context.Context {
	if len(raw) == 0 {
		return ctx
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return ctx
	}
	return ExtractMap(ctx, m)
}

type caseInsensitiveCarrier map[string][]string

func (c caseInsensitiveCarrier) Get(key string) string {
	if vals := c[key]; len(vals) > 0 {
		return vals[0]
	}
	for k, vals := range c {
		if strings.EqualFold(k, key) && len(vals) > 0 {
			return vals[0]
		}
	}
	return ""
}

func (c caseInsensitiveCarrier) Set(key, val string) {
	c[key] = []string{val}
}

func (c caseInsensitiveCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	return keys
}

// InjectHeaders writes W3C trace headers into a case-sensitive header map (e.g. nats.Header).
func InjectHeaders(ctx context.Context, hdr map[string][]string) {
	if hdr == nil {
		return
	}
	otel.GetTextMapPropagator().Inject(ctx, caseInsensitiveCarrier(hdr))
}

// ExtractHeaders restores W3C trace context from a case-insensitive lookup over msg headers.
func ExtractHeaders(ctx context.Context, hdr map[string][]string) context.Context {
	if len(hdr) == 0 {
		return ctx
	}
	return otel.GetTextMapPropagator().Extract(ctx, caseInsensitiveCarrier(hdr))
}

// MetricsHandler serves Prometheus metrics from the default registry.
func MetricsHandler() http.Handler {
	ensureMetricsRegistered()
	return promhttp.Handler()
}

// RecordHTTP records RED counters and latency histograms using bounded route patterns.
func RecordHTTP(service, method, route string, status int, dur time.Duration) {
	ensureMetricsRegistered()
	if route == "" {
		route = "unmatched"
	}
	code := strconv.Itoa(status)
	httpRequestsTotal.WithLabelValues(service, method, route, code).Inc()
	httpRequestDurationSeconds.WithLabelValues(service, method, route, code).Observe(dur.Seconds())
}

// RecordTransferFinished increments the terminal transfer counter by state.
func RecordTransferFinished(state string) {
	ensureMetricsRegistered()
	transfersFinishedTotal.WithLabelValues(state).Inc()
}

// RecordSagaRetry increments the saga step retry counter.
func RecordSagaRetry(step string) {
	ensureMetricsRegistered()
	sagaStepRetriesTotal.WithLabelValues(step).Inc()
}

// RecordOutboxLag updates outbox pending count and oldest age gauges per service.
func RecordOutboxLag(service string, pending int, oldestAgeSeconds float64) {
	ensureMetricsRegistered()
	outboxPendingEvents.WithLabelValues(service).Set(float64(pending))
	outboxOldestAgeSeconds.WithLabelValues(service).Set(oldestAgeSeconds)
}

// RecordDeadLetter increments the notification dead-letter counter.
func RecordDeadLetter() {
	ensureMetricsRegistered()
	notificationDeadLettersTotal.Inc()
}

// RecordReconciliationDiscrepancies sets the latest reconciliation discrepancy count.
func RecordReconciliationDiscrepancies(n int) {
	ensureMetricsRegistered()
	reconciliationDiscrepancies.Set(float64(n))
}

// RecordPoolStats updates pgxpool wait and acquired connection gauges.
func RecordPoolStats(service, poolRole string, waitCount int64, waitDur time.Duration, acquired int32) {
	ensureMetricsRegistered()
	pgxpoolWaitCount.WithLabelValues(service, poolRole).Set(float64(waitCount))
	pgxpoolWaitDurationSeconds.WithLabelValues(service, poolRole).Set(waitDur.Seconds())
	pgxpoolAcquiredConns.WithLabelValues(service, poolRole).Set(float64(acquired))
}
