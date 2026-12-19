package telemetry_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
)

func TestInitNoopAndAsyncTracePropagation(t *testing.T) {
	ctx := context.Background()
	shutdown, err := telemetry.Init(ctx, "test-svc", "dev", "")
	if err != nil {
		t.Fatalf("Init no-op: %v", err)
	}
	_ = shutdown(ctx)

	// Wire an in-memory SDK TracerProvider to verify real TraceID propagation & log correlation.
	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(ctx) }()
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))

	parentCtx, span := tp.Tracer("test").Start(ctx, "parent")
	expectedTID := span.SpanContext().TraceID().String()
	expectedSID := span.SpanContext().SpanID().String()

	// 1. Log correlation auto-attaches trace_id & span_id
	var logBuf bytes.Buffer
	logger := logging.NewWithWriter(&logBuf, "prod", "test-svc", "0.1.0")
	logger.InfoContext(parentCtx, "hello trace")
	if !strings.Contains(logBuf.String(), expectedTID) || !strings.Contains(logBuf.String(), expectedSID) {
		t.Fatalf("expected trace_id=%s span_id=%s in log: %s", expectedTID, expectedSID, logBuf.String())
	}

	// 2. InjectJSON -> fresh context -> ExtractJSON preserves TraceID
	raw := telemetry.InjectJSON(parentCtx)
	span.End()
	if len(raw) == 0 {
		t.Fatal("expected non-empty trace_context JSON")
	}

	restoredCtx := telemetry.ExtractJSON(context.Background(), raw)
	_, childSpan := tp.Tracer("worker").Start(restoredCtx, "child")
	gotTID := childSpan.SpanContext().TraceID().String()
	childSpan.End()
	if gotTID != expectedTID {
		t.Fatalf("restored trace_id=%s, want %s", gotTID, expectedTID)
	}

	restoredFromHdr := telemetry.ExtractHeaders(context.Background(), map[string][]string{
		"traceparent": {"00-" + expectedTID + "-" + expectedSID + "-01"},
	})
	_, hdrChild := tp.Tracer("nats").Start(restoredFromHdr, "consume")
	if hdrChild.SpanContext().TraceID().String() != expectedTID {
		t.Fatalf("ExtractHeaders lowercase traceparent=%s, want %s", hdrChild.SpanContext().TraceID(), expectedTID)
	}
	hdrChild.End()
}

func TestBoundedRouteCardinalityInMetrics(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/wallets/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("GET /metrics", telemetry.MetricsHandler())

	h := httpx.ChainObserved("cardtest", mux, logger)

	for range 20 {
		req := httptest.NewRequest(http.MethodGet, "/v1/wallets/"+uuid.NewString(), nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("unexpected status %d", rec.Code)
		}
	}

	mReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	mRec := httptest.NewRecorder()
	h.ServeHTTP(mRec, mReq)
	body := mRec.Body.String()

	if !strings.Contains(body, `http_requests_total{method="GET",route="GET /v1/wallets/{id}",service="cardtest",status="200"} 20`) {
		t.Fatalf("expected bounded route series with count 20 in metrics output:\n%s", body)
	}
}
