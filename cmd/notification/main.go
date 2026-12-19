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
	"github.com/vrundupadhyay/payments/internal/notification"
	"github.com/vrundupadhyay/payments/internal/platform/config"
	"github.com/vrundupadhyay/payments/internal/platform/health"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
	"github.com/vrundupadhyay/payments/internal/platform/natsx"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
)

var version = "dev"

func main() {
	replayDLQ := flag.Bool("replay-dead-letters", false, "replay stored dead_letters rows and exit")
	healthcheck := flag.Bool("healthcheck", false, "probe local /readyz and exit")
	runMigrate := flag.Bool("migrate", false, "apply embedded notification migrations and exit")
	flag.Parse()

	l := config.New()
	env := l.OneOf("APP_ENV", "dev", "dev", "prod")
	addr := l.String("HTTP_ADDR", ":8084")
	if *healthcheck {
		if err := health.RunCheck(addr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	otelEndpoint := l.String("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	natsURL := l.String("NATS_URL", "nats://localhost:4222")
	authURL := l.String("AUTH_URL", "http://localhost:8082")
	smtpAddr := l.String("SMTP_ADDR", "localhost:1025")
	var dsn string
	if env == "prod" {
		dsn = l.Required("DB_DSN")
	} else {
		dsn = l.String("DB_DSN", "postgres://payments:payments@localhost:5433/notification?sslmode=disable")
	}
	logger := logging.New(env, "notification", version)
	if err := l.Err(); err != nil {
		logger.Error("invalid config", "err", err)
		os.Exit(1)
	}
	if *runMigrate {
		if err := db.MigrateService(dsn, "notification"); err != nil {
			logger.Error("notification migration failed", "err", err)
			os.Exit(1)
		}
		logger.Info("notification migrations applied")
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownOTel, err := telemetry.Init(ctx, "notification", env, otelEndpoint)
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
		logger.Error("connect notification postgres", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	authClient := notification.NewAuthClient(authURL)
	mailer := notification.NewSMTPSender(smtpAddr, "no-reply@velocity.local")

	if *replayDLQ {
		worker := notification.NewWorker(pool, nil, authClient, mailer, logger)
		n, err := worker.ReplayDeadLetters(ctx, 100)
		if err != nil {
			logger.Error("replay dead letters failed", "replayed", n, "err", err)
			os.Exit(1)
		}
		fmt.Printf("replayed %d dead letters\n", n)
		return
	}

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

	worker := notification.NewWorker(pool, js, authClient, mailer, logger)
	go func() {
		if err := worker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("notification consumer error", "err", err)
		}
	}()

	hm := health.NewManager(health.DrainDelayFromEnv())
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", hm.HealthzHandler())
	mux.HandleFunc("GET /readyz", hm.ReadyzHandler(pool.Ping))

	mux.Handle("GET /metrics", telemetry.MetricsHandler())

	srv := &http.Server{
		Addr:              addr,
		Handler:           httpx.ChainObserved("notification", mux, logger),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		logger.Info("notification server listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("notification server error", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
	}

	logger.Info("notification draining before shutdown", "delay", hm.DrainDelay())
	hm.WaitDrain()
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		logger.LogAttrs(shutCtx, slog.LevelWarn, "shutdown error", slog.Any("err", err))
	}
}
