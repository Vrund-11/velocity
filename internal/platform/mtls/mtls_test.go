package mtls_test

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/vrundupadhyay/payments/internal/platform/mtls"
)

func TestMutualTLSSANPeerAllowlistEnforced(t *testing.T) {
	dir := t.TempDir()
	if err := mtls.GenerateDevCA(dir, "auth", "notification", "wallet"); err != nil {
		t.Fatalf("GenerateDevCA: %v", err)
	}
	ca := filepath.Join(dir, "ca.crt")

	// Auth internal server allows ONLY notification & gateway peers.
	srvTLS, err := mtls.ServerTLSConfig(ca, filepath.Join(dir, "auth.crt"), filepath.Join(dir, "auth.key"), "notification", "gateway")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	ts.TLS = srvTLS
	ts.StartTLS()
	defer ts.Close()

	// 1. Authorized peer (notification) succeeds
	notifTLS, err := mtls.ClientTLSConfig(ca, filepath.Join(dir, "notification.crt"), filepath.Join(dir, "notification.key"), "auth")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: notifTLS}}).Get(ts.URL)
	if err != nil {
		t.Fatalf("authorized peer failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}

	// 2. Unauthorized peer (wallet presenting valid CA-signed cert) is rejected at TLS handshake (Break-It Lab #1)
	walletTLS, err := mtls.ClientTLSConfig(ca, filepath.Join(dir, "wallet.crt"), filepath.Join(dir, "wallet.key"), "auth")
	if err != nil {
		t.Fatal(err)
	}
	resp2, err := (&http.Client{Transport: &http.Transport{TLSClientConfig: walletTLS}}).Get(ts.URL)
	if err == nil {
		_ = resp2.Body.Close()
		t.Fatal("expected unauthorized wallet cert to fail mTLS handshake")
	}

	// 3. Verify TLS 1.3 minimum enforced
	if srvTLS.MinVersion != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3 min version")
	}
}
