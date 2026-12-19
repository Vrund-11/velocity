package health_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vrundupadhyay/payments/internal/platform/health"
)

func TestHealthzStaysOKWhileReadyzFlips503OnDrain(t *testing.T) {
	mgr := health.NewManager(10 * time.Millisecond)

	hz := mgr.HealthzHandler()
	rz := mgr.ReadyzHandler(func(context.Context) error { return nil })

	// 1. Healthy & ready initially
	rec := httptest.NewRecorder()
	hz.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz=%d, want 200", rec.Code)
	}
	rec = httptest.NewRecorder()
	rz.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("readyz=%d, want 200", rec.Code)
	}

	// 2. DB failure turns readyz 503 while healthz remains 200
	rzFail := mgr.ReadyzHandler(func(context.Context) error { return errors.New("db down") })
	rec = httptest.NewRecorder()
	rzFail.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz on ping error=%d, want 503", rec.Code)
	}

	// 3. SIGTERM drain flips readyz 503 while healthz stays 200
	mgr.StartDrain()
	rec = httptest.NewRecorder()
	rz.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz while draining=%d, want 503", rec.Code)
	}
	rec = httptest.NewRecorder()
	hz.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz while draining=%d, want 200", rec.Code)
	}
}
