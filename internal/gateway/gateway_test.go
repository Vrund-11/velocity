package gateway_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"google.golang.org/grpc"

	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/auth"
	"github.com/vrundupadhyay/payments/internal/gateway"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/grpcx"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/idempotency"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/ratelimit"
	"github.com/vrundupadhyay/payments/internal/wallet"
	"github.com/vrundupadhyay/payments/internal/wallet/walletclient"
)

func TestGatewayAuthGRPCOwnershipAndCrossTenant404(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	ctx := context.Background()
	wDSN := os.Getenv("TEST_WALLET_DB_DSN")
	if wDSN == "" {
		wDSN = "postgres://payments:payments@localhost:5433/wallet?sslmode=disable"
	}
	aDSN := os.Getenv("TEST_AUTH_DB_DSN")
	if aDSN == "" {
		aDSN = "postgres://payments:payments@localhost:5433/auth?sslmode=disable"
	}
	wPool, err := postgres.NewPool(ctx, wDSN, 10)
	if err != nil {
		t.Skipf("wallet db unavailable: %v", err)
	}
	defer wPool.Close()
	aPool, err := postgres.NewPool(ctx, aDSN, 10)
	if err != nil {
		t.Skipf("auth db unavailable: %v", err)
	}
	defer aPool.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer := authn.NewSigner(priv, "dev-1", 15*time.Minute)
	verifier := authn.NewVerifier(pub)

	// Start auth httptest server
	authSvc := auth.NewService(aPool, authn.NewPasswordHasher(4), signer)
	authMux := http.NewServeMux()
	auth.NewHandler(authSvc, verifier, logger).Register(authMux)
	authTS := httptest.NewServer(httpx.Chain(authMux, logger))
	defer authTS.Close()

	// Start wallet gRPC server on ephemeral TCP listener
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	grpcSrv := grpc.NewServer(
		grpc.ChainUnaryInterceptor(
			grpcx.UnaryRequestID(),
			grpcx.UnaryLogging(logger),
			grpcx.UnaryRecover(logger),
			grpcx.UnaryErrors(),
			grpcx.UnaryAuth(verifier),
		),
	)
	walletSvc := wallet.NewService(wallet.NewPGStore(wPool))
	idem := idempotency.NewStore(wPool, nil, logger)
	walletv1.RegisterWalletServiceServer(grpcSrv, wallet.NewGRPCServer(walletSvc, idem, logger))
	go func() { _ = grpcSrv.Serve(ln) }()
	defer grpcSrv.Stop()

	conn, err := walletclient.NewDialConn(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	gw, err := gateway.NewServer(authTS.URL, authTS.URL, walletclient.NewClient(conn), verifier, ratelimit.NewLimiter(nil, logger), logger, []string{"http://localhost:3000"})
	if err != nil {
		t.Fatal(err)
	}
	gwTS := httptest.NewServer(gw.Handler())
	defer gwTS.Close()

	suffix := time.Now().Format("150405.000000")
	reg := func(email string) auth.TokenPair {
		resp, err := http.Post(gwTS.URL+"/v1/auth/register", "application/json", bytes.NewBufferString(`{"email":"`+email+`","password":"Password123"}`))
		if err != nil || resp.StatusCode != http.StatusCreated {
			t.Fatalf("register %s failed: err=%v resp=%v", email, err, resp)
		}
		defer func() { _ = resp.Body.Close() }()
		var tp auth.TokenPair
		_ = json.NewDecoder(resp.Body).Decode(&tp)
		return tp
	}

	alice := reg("gw-alice-" + suffix + "@example.com")
	bob := reg("gw-bob-" + suffix + "@example.com")

	// Alice creates wallet via gateway (even if rogue owner_id sent, unknown fields or JWT sub wins)
	req, _ := http.NewRequest(http.MethodPost, gwTS.URL+"/v1/wallets", bytes.NewBufferString(`{"name":"Alice Main","currency":"USD"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+alice.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create wallet failed: err=%v code=%v", err, resp)
	}
	var w wallet.Wallet
	_ = json.NewDecoder(resp.Body).Decode(&w)
	_ = resp.Body.Close()
	if w.OwnerID != alice.User.ID {
		t.Fatalf("wallet owner=%s want alice=%s", w.OwnerID, alice.User.ID)
	}

	// Bob tries to read Alice's wallet -> MUST return 404 (not 403 or 200)
	bobReq, _ := http.NewRequest(http.MethodGet, gwTS.URL+"/v1/wallets/"+w.ID.String(), nil)
	bobReq.Header.Set("Authorization", "Bearer "+bob.AccessToken)
	bobResp, err := http.DefaultClient.Do(bobReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = bobResp.Body.Close()
	if bobResp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant wallet read status = %d, want 404", bobResp.StatusCode)
	}
}
