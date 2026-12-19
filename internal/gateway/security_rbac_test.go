package gateway_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"

	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/gateway"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/grpcx"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/ratelimit"
	"github.com/vrundupadhyay/payments/internal/transfer"
	"github.com/vrundupadhyay/payments/internal/wallet"
	"github.com/vrundupadhyay/payments/internal/wallet/walletclient"
)

func TestSecurityHeadersScrubbingAndRBAC403ThenAuditLog(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	ctx := context.Background()
	wDSN := os.Getenv("TEST_WALLET_DB_DSN")
	if wDSN == "" {
		wDSN = "postgres://payments:payments@localhost:5433/wallet?sslmode=disable"
	}
	tDSN := os.Getenv("TEST_TRANSFER_DB_DSN")
	if tDSN == "" {
		tDSN = "postgres://payments:payments@localhost:5433/transfer?sslmode=disable"
	}
	wPool, err := postgres.NewPool(ctx, wDSN, 10)
	if err != nil {
		t.Skipf("wallet db unavailable: %v", err)
	}
	defer wPool.Close()
	tPool, err := postgres.NewPool(ctx, tDSN, 10)
	if err != nil {
		t.Skipf("transfer db unavailable: %v", err)
	}
	defer tPool.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer := authn.NewSigner(priv, "dev-1", 15*time.Minute)
	verifier := authn.NewVerifier(pub)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	grpcSrv := grpc.NewServer(grpc.ChainUnaryInterceptor(
		grpcx.UnaryRequestID(), grpcx.UnaryRecover(logger), grpcx.UnaryErrors(), grpcx.UnaryAuth(verifier),
	))
	pgStore := wallet.NewPGStore(wPool)
	walletSvc := wallet.NewService(pgStore)
	walletv1.RegisterWalletServiceServer(grpcSrv, wallet.NewGRPCServer(walletSvc, nil, logger))
	walletv1.RegisterHoldServiceServer(grpcSrv, wallet.NewHoldGRPCServer(pgStore))
	go func() { _ = grpcSrv.Serve(ln) }()
	defer grpcSrv.Stop()

	conn, err := walletclient.NewDialConn(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	// Seed an in_review transfer directly for RBAC gate check
	trSvc := transfer.NewService(tPool, walletclient.NewClient(conn))
	trMux := http.NewServeMux()
	transfer.NewHandler(trSvc, verifier, logger).Register(trMux)
	trTS := httptest.NewServer(httpx.Chain(trMux, logger))
	defer trTS.Close()

	// Dead upstream port to test proxy error scrubbing
	gwSrv, err := gateway.NewServer("http://127.0.0.1:65432", trTS.URL, walletclient.NewClient(conn), verifier, ratelimit.NewLimiter(nil, logger), logger, []string{"http://localhost:3000"})
	if err != nil {
		t.Fatal(err)
	}
	h := gwSrv.Handler()

	// 1. Security headers + error scrubbing (no internal IP 127.0.0.1:65432 leaked)
	recDead := httptest.NewRecorder()
	h.ServeHTTP(recDead, httptest.NewRequest(http.MethodPost, "/v1/auth/login", bytes.NewReader([]byte(`{}`))))
	if recDead.Code != http.StatusBadGateway {
		t.Fatalf("dead upstream=%d want 502", recDead.Code)
	}
	if strings.Contains(recDead.Body.String(), "65432") || strings.Contains(recDead.Body.String(), "127.0.0.1") {
		t.Fatalf("internal upstream host/port leaked: %s", recDead.Body.String())
	}
	for hdr, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
	} {
		if got := recDead.Header().Get(hdr); got != want {
			t.Fatalf("header %s=%q want %q", hdr, got, want)
		}
	}

	// 2. RBAC: plain {user} gets 403 Forbidden; {user, reviewer} gets 200 & writes audit_log
	trID := uuid.New()
	userID := uuid.New()
	if _, err := tPool.Exec(ctx, `
		INSERT INTO transfers (id, user_id, from_wallet_id, to_wallet_id, amount, currency, idempotency_key, state)
		VALUES ($1, $2, $3, $4, 150000, 'USD', $5, 'in_review')`,
		trID, userID, uuid.New(), uuid.New(), "rbac-"+trID.String(),
	); err != nil {
		t.Fatal(err)
	}

	userTok, _ := signer.SignAccessToken(userID, "user@example.com", []string{"user"})
	reqUser := httptest.NewRequest(http.MethodPost, "/v1/transfers/"+trID.String()+"/approve", nil)
	reqUser.Header.Set("Authorization", "Bearer "+userTok)
	recUser := httptest.NewRecorder()
	h.ServeHTTP(recUser, reqUser)
	if recUser.Code != http.StatusForbidden {
		t.Fatalf("plain user approve=%d want 403 (%s)", recUser.Code, recUser.Body.String())
	}

	revID := uuid.New()
	revTok, _ := signer.SignAccessToken(revID, "ops@example.com", []string{"user", "reviewer"})
	reqRev := httptest.NewRequest(http.MethodPost, "/v1/transfers/"+trID.String()+"/approve", nil)
	reqRev.Header.Set("Authorization", "Bearer "+revTok)
	recRev := httptest.NewRecorder()
	h.ServeHTTP(recRev, reqRev)
	if recRev.Code != http.StatusOK {
		t.Fatalf("reviewer approve=%d want 200 (%s)", recRev.Code, recRev.Body.String())
	}

	var auditAction string
	if err := tPool.QueryRow(ctx, `SELECT action FROM audit_log WHERE target_id = $1 AND actor_id = $2`, trID, revID).Scan(&auditAction); err != nil {
		t.Fatalf("expected audit_log entry: %v", err)
	}
	if auditAction != "transfer.approved" {
		t.Fatalf("audit action=%q want transfer.approved", auditAction)
	}
}
