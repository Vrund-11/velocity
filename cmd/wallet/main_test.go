package main

import (
	"context"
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

func TestHealthzAndMethodRouting(t *testing.T) {
	mux := newMux(testLogger())

	t.Run("GET /healthz returns 200 json", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Fatalf("content-type = %q, want application/json", ct)
		}
		if body := strings.TrimSpace(rec.Body.String()); body != `{"status":"ok"}` {
			t.Fatalf("body = %q, want {\"status\":\"ok\"}", body)
		}
	})

	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		t.Run(method+" /healthz returns 405", func(t *testing.T) {
			req := httptest.NewRequest(method, "/healthz", nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s status = %d, want 405", method, rec.Code)
			}
			if allow := rec.Header().Get("Allow"); !strings.Contains(allow, "GET") {
				t.Fatalf("Allow header = %q, expected GET", allow)
			}
		})
	}
}

func TestServerConfigAndGracefulDrain(t *testing.T) {
	srv := newServer(":0", testLogger())
	if srv.ReadHeaderTimeout != 5*time.Second {
		t.Fatalf("ReadHeaderTimeout = %v, want 5s", srv.ReadHeaderTimeout)
	}

	mux := newMux(testLogger())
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

	// Let Shutdown close listener, then release handler
	time.Sleep(50 * time.Millisecond)
	close(release)

	if code := <-respCh; code != http.StatusOK {
		t.Fatalf("in-flight status = %d, want 200", code)
	}
	if err := <-shutDone; err != nil {
		t.Fatalf("shutdown err = %v", err)
	}
}
