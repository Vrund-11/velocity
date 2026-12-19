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

	"github.com/vrundupadhyay/payments/internal/notification"
	"github.com/vrundupadhyay/payments/internal/platform/config"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
	"github.com/vrundupadhyay/payments/internal/platform/natsx"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
)

func main() {
	replayDLQ := flag.Bool("replay-dead-letters", false, "replay stored dead_letters rows and exit")
	flag.Parse()

	l := config.New()
	env := l.OneOf("APP_ENV", "dev", "dev", "prod")
	addr := l.String("HTTP_ADDR", ":8084")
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
	logger := logging.New(env, "notification", "0.1.0")
	if err := l.Err(); err != nil {
		logger.Error("invalid config", "err", err)
		os.Exit(1)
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

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not ready"})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})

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

	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		logger.LogAttrs(shutCtx, slog.LevelWarn, "shutdown error", slog.Any("err", err))
	}
}
