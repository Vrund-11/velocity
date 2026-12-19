package httpx

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
)

const maxJSONBodyBytes = 1 << 20 // 1 MiB

type envelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	Details   map[string]string `json:"details,omitempty"`
	RequestID string            `json:"request_id,omitempty"`
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// RequestID reads X-Request-ID or generates a random hex request ID.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" {
			var b [8]byte
			_, _ = rand.Read(b[:])
			id = "req-" + hex.EncodeToString(b[:])
		}
		w.Header().Set("X-Request-ID", id)
		ctx := logging.WithRequestID(r.Context(), id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// AccessLog logs every HTTP request with pattern, status, and duration.
func AccessLog(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(sw, r)
			logger.InfoContext(r.Context(), "http request",
				"method", r.Method,
				"path", r.URL.Path,
				"pattern", r.Pattern,
				"status", sw.status,
				"duration_ms", time.Since(start).Milliseconds(),
			)
		})
	}
}

// Recover converts panics inside handlers into clean 500 JSON responses.
func Recover(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.ErrorContext(r.Context(), "panic recovered", "panic", rec, "stack", string(debug.Stack()))
					Error(w, r, logger, apperr.Internal(nil))
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// Chain wraps handler with RequestID -> AccessLog -> Recover.
func Chain(h http.Handler, logger *slog.Logger) http.Handler {
	return RequestID(AccessLog(logger)(Recover(logger)(h)))
}

// DecodeJSON enforces <=1MB body, rejects unknown fields, and rejects trailing JSON values.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return apperr.PayloadTooLarge("request body exceeds 1MB limit")
		}
		return apperr.BadRequest("invalid_json", "malformed or invalid JSON body")
	}

	var trailing struct{}
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return apperr.BadRequest("invalid_json", "request body must contain a single JSON object")
	}
	return nil
}

// WriteJSON encodes v as JSON with the given status code.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Error writes a structured error JSON envelope without leaking internal error details.
func Error(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	reqID := logging.RequestID(r.Context())
	ae, ok := apperr.As(err)
	if !ok {
		logger.ErrorContext(r.Context(), "unexpected error", "err", err)
		WriteJSON(w, http.StatusInternalServerError, envelope{
			Error: errorBody{
				Code:      "internal_error",
				Message:   "internal server error",
				RequestID: reqID,
			},
		})
		return
	}
	if ae.Status >= 500 && ae.Err != nil {
		logger.ErrorContext(r.Context(), "internal error", "code", ae.Code, "err", ae.Err)
	}
	WriteJSON(w, ae.Status, envelope{
		Error: errorBody{
			Code:      ae.Code,
			Message:   ae.Message,
			Details:   ae.Details,
			RequestID: reqID,
		},
	})
}
