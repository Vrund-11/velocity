package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestHealthzReadyzAndMethodRouting(t *testing.T) {
	okMux := newMux(testLogger(), func(context.Context) error { return nil }, nil)

	t.Run("GET /healthz returns 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		okMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("GET /readyz returns 200 when ping succeeds and 503 when ping fails", func(t *testing.T) {
		rec := httptest.NewRecorder()
		okMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("readyz status=%d want 200", rec.Code)
		}

		failMux := newMux(testLogger(), func(context.Context) error { return errors.New("db down") }, nil)
		rec2 := httptest.NewRecorder()
		failMux.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec2.Code != http.StatusServiceUnavailable {
			t.Fatalf("readyz down status=%d want 503", rec2.Code)
		}
	})

	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		t.Run(method+" /healthz returns 405", func(t *testing.T) {
			rec := httptest.NewRecorder()
			okMux.ServeHTTP(rec, httptest.NewRequest(method, "/healthz", nil))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s status = %d, want 405", method, rec.Code)
			}
		})
	}
}

func TestGracefulDrain(t *testing.T) {
	mux := http.NewServeMux()
	started := make(chan struct{})
	release := make(chan struct{})
	mux.HandleFunc("GET /slow", func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	testSrv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = testSrv.Serve(ln) }()

	respCh := make(chan int, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/slow")
		if err != nil {
			respCh <- -1
			return
		}
		_ = resp.Body.Close()
		respCh <- resp.StatusCode
	}()

	<-started
	shutDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		shutDone <- testSrv.Shutdown(ctx)
	}()

	time.Sleep(50 * time.Millisecond)
	close(release)

	if code := <-respCh; code != http.StatusOK {
		t.Fatalf("in-flight status = %d, want 200", code)
	}
	if err := <-shutDone; err != nil {
		t.Fatalf("shutdown err = %v", err)
	}
}
