package httpx_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
)

type sampleReq struct {
	Name string `json:"name"`
}

func TestDecodeJSONStrictRules(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{name: "valid single json", body: `{"name":"alice"}`, wantStatus: http.StatusOK},
		{name: "unknown field", body: `{"name":"alice","extra":true}`, wantStatus: http.StatusBadRequest},
		{name: "trailing token", body: `{"name":"alice"}{"rogue":1}`, wantStatus: http.StatusBadRequest},
		{name: "oversized >1MB", body: `{"name":"` + strings.Repeat("a", (1<<20)+128) + `"}`, wantStatus: http.StatusRequestEntityTooLarge},
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewBufferString(tc.body))
			rec := httptest.NewRecorder()
			var dst sampleReq
			err := httpx.DecodeJSON(rec, req, &dst)
			if tc.wantStatus == http.StatusOK {
				if err != nil {
					t.Fatalf("unexpected err: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			httpx.Error(rec, req, logger, err)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestErrorEnvelopeHidesInternalCause(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /boom", func(w http.ResponseWriter, r *http.Request) {
		httpx.Error(w, r, logger, errors.New("pq: password authentication failed for payments"))
	})
	mux.HandleFunc("GET /rule", func(w http.ResponseWriter, r *http.Request) {
		httpx.Error(w, r, logger, apperr.Validation("bad", map[string]string{"currency": "bad"}))
	})

	h := httpx.Chain(mux, logger)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "password authentication failed") {
		t.Fatalf("internal DB error leaked to caller: %s", rec.Body.String())
	}
	var env map[string]map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if env["error"]["request_id"] == "" {
		t.Fatalf("expected request_id in envelope, got %v", env)
	}
}
