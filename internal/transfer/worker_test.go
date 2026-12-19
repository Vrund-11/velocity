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
	"google.golang.org/grpc"

	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/grpcx"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/transfer"
	"github.com/vrundupadhyay/payments/internal/wallet"
	"github.com/vrundupadhyay/payments/internal/wallet/walletclient"
)

func TestTransferSagaCompletedAndFrozenCompensation(t *testing.T) {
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
	aliceTok, _ := signer.SignAccessToken(aliceID, "alice@example.com", nil)
	aliceCtx := authn.WithRawToken(authn.WithCaller(ctx, authn.Caller{UserID: aliceID}), aliceTok)

	aliceW, err := walletSvc.CreateWallet(ctx, aliceID, "SagaAlice", "USD")
	if err != nil {
		t.Fatal(err)
	}
	bobW, err := walletSvc.CreateWallet(ctx, bobID, "SagaBob", "USD")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := walletSvc.Deposit(ctx, aliceW.ID, 10000, "saga-seed-"+aliceW.ID.String(), "seed"); err != nil {
		t.Fatal(err)
	}

	svc := transfer.NewService(tPool, walletclient.NewClient(conn))
	worker := transfer.NewWorker(svc, walletclient.NewHoldClient(conn), logger)

	// 1. Happy saga: pending -> funds_held -> completed
	view, _, err := svc.InitiateTransfer(aliceCtx, transfer.CreateTransferInput{
		UserID: aliceID, FromWalletID: aliceW.ID, ToWalletID: bobW.ID,
		Amount: 2500, Description: "Happy", IdempotencyKey: "saga-ok-" + uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		worker.ProcessAvailable(ctx)
	}
	got, err := svc.GetTransfer(ctx, aliceID, view.ID)
	if err != nil || got.State != "completed" {
		t.Fatalf("happy saga state=%s err=%v", got.State, err)
	}
	balB, _ := walletSvc.GetBalance(ctx, bobW.ID)
	if balB.Balance != 2500 {
		t.Fatalf("bob balance=%d want 2500", balB.Balance)
	}

	// 2. Capture refusal compensation: freeze Bob -> pending -> funds_held -> compensating -> reversed
	if _, err := wPool.Exec(ctx, `UPDATE accounts SET frozen = true WHERE id = $1`, bobW.ID); err != nil {
		t.Fatal(err)
	}
	view2, _, err := svc.InitiateTransfer(aliceCtx, transfer.CreateTransferInput{
		UserID: aliceID, FromWalletID: aliceW.ID, ToWalletID: bobW.ID,
		Amount: 3000, Description: "Frozen", IdempotencyKey: "saga-rev-" + uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		worker.ProcessAvailable(ctx)
	}
	got2, err := svc.GetTransfer(ctx, aliceID, view2.ID)
	if err != nil || got2.State != "reversed" {
		t.Fatalf("compensated saga state=%s reason=%q err=%v", got2.State, got2.FailureReason, err)
	}
	balA, _ := walletSvc.GetBalance(ctx, aliceW.ID)
	if balA.Balance != 7500 {
		t.Fatalf("alice restored balance=%d want 7500", balA.Balance)
	}
}
