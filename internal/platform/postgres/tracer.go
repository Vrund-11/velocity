package postgres

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
)

// QueryTracer instruments pgx SQL queries using sqlc comment names without logging bind parameters.
type QueryTracer struct{}

func (t *QueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	// Skip rootless background poll queries (e.g. idle outbox/saga tickers) to keep traces focused.
	if !trace.SpanFromContext(ctx).SpanContext().IsValid() {
		return ctx
	}
	name := extractQueryName(data.SQL)
	ctx, _ = telemetry.Tracer("pgx").Start(ctx, "db "+name,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("db.system.name", "postgresql"),
			attribute.String("db.operation.name", name),
		),
	)
	return ctx
}

func (t *QueryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	if data.Err != nil {
		span.RecordError(data.Err)
		span.SetStatus(codes.Error, data.Err.Error())
	}
	span.End()
}

func extractQueryName(sqlText string) string {
	trimmed := strings.TrimSpace(sqlText)
	if strings.HasPrefix(trimmed, "-- name:") {
		line, _, _ := strings.Cut(trimmed, "\n")
		fields := strings.Fields(strings.TrimPrefix(line, "-- name:"))
		if len(fields) > 0 {
			return fields[0]
		}
	}
	if trimmed == "" {
		return "query"
	}
	verb, _, _ := strings.Cut(trimmed, " ")
	return strings.ToLower(verb)
}
