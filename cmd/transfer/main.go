package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/vrundupadhyay/payments/db"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/config"
	"github.com/vrundupadhyay/payments/internal/platform/health"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
	"github.com/vrundupadhyay/payments/internal/platform/natsx"
	"github.com/vrundupadhyay/payments/internal/platform/outbox"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
	"github.com/vrundupadhyay/payments/internal/transfer"
	"github.com/vrundupadhyay/payments/internal/wallet/walletclient"
)

var version = "dev"

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe local /readyz and exit")
	runMigrate := flag.Bool("migrate", false, "apply embedded transfer migrations and exit")
	flag.Parse()

	l := config.New()
	env := l.OneOf("APP_ENV", "dev", "dev", "prod")
	addr := l.String("HTTP_ADDR", ":8083")
	if *healthcheck {
		if err := health.RunCheck(addr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	otelEndpoint := l.String("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	walletGRPC := l.String("WALLET_GRPC_ADDR", "localhost:9081")
	natsURL := l.String("NATS_URL", "nats://localhost:4222")
	var dsn, pubKeySpec string
	if env == "prod" {
		dsn = l.Required("DB_DSN")
		if !*runMigrate {
			pubKeySpec = l.Required("JWT_PUBLIC_KEY")
		}
	} else {
		dsn = l.String("DB_DSN", "postgres://payments:payments@localhost:5433/transfer?sslmode=disable")
		pubKeySpec = l.String("JWT_PUBLIC_KEY", "secrets/dev-public.pem")
	}
	logger := logging.New(env, "transfer", version)
	if err := l.Err(); err != nil {
		logger.Error("invalid config", "err", err)
		os.Exit(1)
	}
	if *runMigrate {
		if err := db.MigrateService(dsn, "transfer"); err != nil {
			logger.Error("transfer migration failed", "err", err)
			os.Exit(1)
		}
		logger.Info("transfer migrations applied")
		return
	}

	pubKey, err := authn.LoadPublicKey(pubKeySpec)
	if err != nil {
		logger.Error("load JWT_PUBLIC_KEY", "err", err)
		os.Exit(1)
	}
	verifier := authn.NewVerifier(pubKey)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownOTel, err := telemetry.Init(ctx, "transfer", env, otelEndpoint)
	if err != nil {
		logger.Error("init telemetry", "err", err)
		os.Exit(1)
	}
	defer func() {
		tCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownOTel(tCtx)
	}()

	pool, err := postgres.NewPool(ctx, dsn, 20)
	if err != nil {
		logger.Error("connect transfer postgres", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	conn, err := walletclient.NewDialConn(walletGRPC)
	if err != nil {
		logger.Error("dial wallet grpc", "err", err)
		os.Exit(1)
	}
	defer func() { _ = conn.Close() }()

	if nc, js, nErr := natsx.Connect(natsURL); nErr != nil {
		logger.Warn("nats unavailable; transfer outbox relay disabled", "err", nErr)
	} else {
		defer nc.Close()
		if sErr := natsx.EnsureStreams(ctx, js); sErr != nil {
			logger.Warn("ensure nats streams failed", "err", sErr)
		}
		relay := outbox.NewRelay(pool, js, logger, "transfer")
		go func() { _ = relay.Run(ctx) }()
	}

	svc := transfer.NewService(pool, walletclient.NewClient(conn))
	worker := transfer.NewWorker(svc, walletclient.NewHoldClient(conn), logger)
	go func() { _ = worker.Run(ctx) }()

	hm := health.NewManager(health.DrainDelayFromEnv())
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", hm.HealthzHandler())
	mux.HandleFunc("GET /readyz", hm.ReadyzHandler(pool.Ping))
	mux.Handle("GET /metrics", telemetry.MetricsHandler())
	transfer.NewHandler(svc, verifier, logger).Register(mux)

	srv := &http.Server{
		Addr:              addr,
		Handler:           httpx.ChainObserved("transfer", mux, logger),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("transfer server listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("transfer error", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
	}

	logger.Info("transfer draining before shutdown", "delay", hm.DrainDelay())
	hm.WaitDrain()
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		logger.LogAttrs(shutCtx, slog.LevelWarn, "shutdown error", slog.Any("err", err))
	}
}
