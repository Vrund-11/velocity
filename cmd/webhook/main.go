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
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
	"github.com/vrundupadhyay/payments/internal/webhook"
)

var version = "dev"

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe local /readyz and exit")
	runMigrate := flag.Bool("migrate", false, "apply embedded webhook migrations and exit")
	flag.Parse()

	l := config.New()
	env := l.OneOf("APP_ENV", "dev", "dev", "prod")
	addr := l.String("HTTP_ADDR", ":8085")
	if *healthcheck {
		if err := health.RunCheck(addr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	otelEndpoint := l.String("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	natsURL := l.String("NATS_URL", "nats://localhost:4222")
	var dsn, pubKeySpec string
	if env == "prod" {
		dsn = l.Required("DB_DSN")
		if !*runMigrate {
			pubKeySpec = l.Required("JWT_PUBLIC_KEY")
		}
	} else {
		dsn = l.String("DB_DSN", "postgres://payments:payments@localhost:5433/webhook?sslmode=disable")
		pubKeySpec = l.String("JWT_PUBLIC_KEY", "secrets/dev-public.pem")
	}
	logger := logging.New(env, "webhook", version)
	if err := l.Err(); err != nil {
		logger.Error("invalid config", "err", err)
		os.Exit(1)
	}
	if *runMigrate {
		if err := db.MigrateService(dsn, "webhook"); err != nil {
			logger.Error("webhook migration failed", "err", err)
			os.Exit(1)
		}
		logger.Info("webhook migrations applied")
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

	shutdownOTel, err := telemetry.Init(ctx, "webhook", env, otelEndpoint)
	if err != nil {
		logger.Error("init telemetry", "err", err)
		os.Exit(1)
	}
	defer func() {
		tCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownOTel(tCtx)
	}()

	pool, err := postgres.NewPool(ctx, dsn, 15)
	if err != nil {
		logger.Error("connect webhook postgres", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	nc, js, err := natsx.Connect(natsURL)
	if err != nil {
		logger.Error("connect nats", "err", err)
		os.Exit(1)
	}
	defer nc.Close()
	if err := natsx.EnsureStreams(ctx, js); err != nil {
		logger.Error("ensure nats streams", "err", err)
		os.Exit(1)
	}

	worker := webhook.NewWorker(pool, js, env == "prod", logger)
	go func() {
		if err := worker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("webhook worker error", "err", err)
		}
	}()

	hm := health.NewManager(health.DrainDelayFromEnv())
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", hm.HealthzHandler())
	mux.HandleFunc("GET /readyz", hm.ReadyzHandler(pool.Ping))
	mux.Handle("GET /metrics", telemetry.MetricsHandler())
	worker.RegisterRoutes(mux, verifier)

	srv := &http.Server{
		Addr:              addr,
		Handler:           httpx.ChainObserved("webhook", mux, logger),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		logger.Info("webhook server listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("webhook error", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
	}

	logger.Info("webhook draining before shutdown", "delay", hm.DrainDelay())
	hm.WaitDrain()
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		logger.LogAttrs(shutCtx, slog.LevelWarn, "shutdown error", slog.Any("err", err))
	}
}
