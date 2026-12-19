package logging

import (
	"context"
	"io"
	"log/slog"
	"os"

	"go.opentelemetry.io/otel/trace"
)

type ctxKey string

const (
	requestIDKey ctxKey = "request_id"
	traceIDKey   ctxKey = "trace_id"
	spanIDKey    ctxKey = "span_id"
)

// WithRequestID stores request_id on context for structured logging.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey, id)
}

// RequestID extracts request_id from context.
func RequestID(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey).(string)
	return v
}

// WithTraceContext stores trace_id and span_id on context for structured logging.
func WithTraceContext(ctx context.Context, traceID, spanID string) context.Context {
	if traceID != "" {
		ctx = context.WithValue(ctx, traceIDKey, traceID)
	}
	if spanID != "" {
		ctx = context.WithValue(ctx, spanIDKey, spanID)
	}
	return ctx
}

// ContextHandler attaches request_id, trace_id, and span_id from ctx onto slog records.
type ContextHandler struct {
	next slog.Handler
}

func (h *ContextHandler) Enabled(ctx context.Context, lvl slog.Level) bool {
	return h.next.Enabled(ctx, lvl)
}

func (h *ContextHandler) Handle(ctx context.Context, r slog.Record) error {
	if id := RequestID(ctx); id != "" {
		r.AddAttrs(slog.String("request_id", id))
	}
	tid, _ := ctx.Value(traceIDKey).(string)
	sid, _ := ctx.Value(spanIDKey).(string)
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		if tid == "" {
			tid = sc.TraceID().String()
		}
		if sid == "" {
			sid = sc.SpanID().String()
		}
	}
	if tid != "" {
		r.AddAttrs(slog.String("trace_id", tid))
	}
	if sid != "" {
		r.AddAttrs(slog.String("span_id", sid))
	}
	return h.next.Handle(ctx, r)
}

func (h *ContextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &ContextHandler{next: h.next.WithAttrs(attrs)}
}

func (h *ContextHandler) WithGroup(name string) slog.Handler {
	return &ContextHandler{next: h.next.WithGroup(name)}
}

// New builds a service-scoped slog.Logger (text in dev, JSON otherwise).
func New(env, service, version string) *slog.Logger {
	return NewWithWriter(os.Stdout, env, service, version)
}

// NewWithWriter builds a logger writing to w (helpful in tests).
func NewWithWriter(w io.Writer, env, service, version string) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	var base slog.Handler
	if env == "prod" {
		base = slog.NewJSONHandler(w, opts)
	} else {
		base = slog.NewTextHandler(w, opts)
	}
	ch := &ContextHandler{next: base}
	return slog.New(ch).With("service", service, "version", version)
}
