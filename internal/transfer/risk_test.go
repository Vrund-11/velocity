package transfer_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"log/slog"
	"net"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"

	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/grpcx"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/transfer"
	"github.com/vrundupadhyay/payments/internal/transfer/risk"
	"github.com/vrundupadhyay/payments/internal/wallet"
	"github.com/vrundupadhyay/payments/internal/wallet/walletclient"
)

func TestRiskRedisOutageFailsToReviewThenApproveAndReject(t *testing.T) {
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
	grpcSrv := grpc.NewServer(
		grpc.ChainUnaryInterceptor(
			grpcx.UnaryRequestID(),
			grpcx.UnaryLogging(logger),
			grpcx.UnaryRecover(logger),
			grpcx.UnaryErrors(),
			grpcx.UnaryAuth(verifier),
		),
	)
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

	aliceID := uuid.New()
	bobID := uuid.New()
	aliceTok, _ := signer.SignAccessToken(aliceID, "alice-risk@example.com", nil)
	aliceCtx := authn.WithRawToken(authn.WithCaller(ctx, authn.Caller{UserID: aliceID}), aliceTok)

	aliceW, _ := walletSvc.CreateWallet(ctx, aliceID, "RiskAlice", "USD")
	bobW, _ := walletSvc.CreateWallet(ctx, bobID, "RiskBob", "USD")
	if _, err := walletSvc.Deposit(ctx, aliceW.ID, 5000, "risk-seed-"+aliceW.ID.String(), "Seed"); err != nil {
		t.Fatal(err)
	}

	// Dead Redis simulates outage -> must route to in_review with redis_unavailable!
	deadRC := redis.NewClient(&redis.Options{Addr: "127.0.0.1:63999", DialTimeout: 50 * time.Millisecond})
	defer func() { _ = deadRC.Close() }()
	riskEng := risk.NewEngine(deadRC, risk.DefaultConfig())

	svc := transfer.NewService(tPool, walletclient.NewClient(conn))
	worker := transfer.NewWorker(svc, walletclient.NewHoldClient(conn), logger, riskEng)

	view, _, err := svc.InitiateTransfer(aliceCtx, transfer.CreateTransferInput{
		UserID: aliceID, FromWalletID: aliceW.ID, ToWalletID: bobW.ID,
		Amount: 1500, Description: "Redis outage review", IdempotencyKey: "risk-rev-" + uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	worker.ProcessAvailable(ctx)

	got, err := svc.GetTransfer(ctx, aliceID, view.ID)
	if err != nil || got.State != "in_review" {
		t.Fatalf("expected in_review on redis outage, got state=%s err=%v", got.State, err)
	}

	var dec, reason string
	if err := tPool.QueryRow(ctx, `SELECT decision, array_to_string(reasons, ',') FROM risk_decisions WHERE transfer_id = $1`, view.ID).Scan(&dec, &reason); err != nil {
		t.Fatal(err)
	}
	if dec != "review" || reason != "redis_unavailable" {
		t.Fatalf("got risk decision=%q reasons=%q, want review redis_unavailable", dec, reason)
	}

	// Approve -> completes capture
	if _, err := svc.ReviewTransfer(ctx, aliceID, view.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	worker.ProcessAvailable(ctx)
	gotAfter, _ := svc.GetTransfer(ctx, aliceID, view.ID)
	if gotAfter.State != "completed" {
		t.Fatalf("expected completed after approve, got %s", gotAfter.State)
	}

	// Second transfer routed to in_review -> Reject releases held funds cleanly
	view2, _, err := svc.InitiateTransfer(aliceCtx, transfer.CreateTransferInput{
		UserID: aliceID, FromWalletID: aliceW.ID, ToWalletID: bobW.ID,
		Amount: 1000, Description: "Reject review", IdempotencyKey: "risk-rej-" + uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	worker.ProcessAvailable(ctx)
	if _, err := svc.ReviewTransfer(ctx, aliceID, view2.ID, false, "manual_reject"); err != nil {
		t.Fatal(err)
	}
	worker.ProcessAvailable(ctx)
	gotRej, _ := svc.GetTransfer(ctx, aliceID, view2.ID)
	if gotRej.State != "reversed" {
		t.Fatalf("expected reversed after reject, got %s", gotRej.State)
	}
	balA, _ := walletSvc.GetBalance(ctx, aliceW.ID)
	if balA.Balance != 3500 {
		t.Fatalf("alice final balance=%d want 3500", balA.Balance)
	}
}
