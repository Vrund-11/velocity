package gateway_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/vrundupadhyay/payments/internal/gateway"
)

func runProxyBench(b *testing.B, pool httputil.BufferPool) {
	payload := strings.Repeat("x", 16*1024)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	}))
	defer backend.Close()

	u, _ := url.Parse(backend.URL)
	proxy := &httputil.ReverseProxy{
		BufferPool: pool,
		Rewrite:    func(pr *httputil.ProxyRequest) { pr.SetURL(u) },
	}
	edge := httptest.NewServer(proxy)
	defer edge.Close()

	client := edge.Client()
	for b.Loop() {
		resp, err := client.Get(edge.URL)
		if err != nil {
			b.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
}

func BenchmarkReverseProxyNoPool(b *testing.B) {
	runProxyBench(b, nil)
}

func BenchmarkReverseProxySyncPool(b *testing.B) {
	runProxyBench(b, gateway.NewProxyBufferPool())
}
