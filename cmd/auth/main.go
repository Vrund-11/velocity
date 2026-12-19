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
	"github.com/vrundupadhyay/payments/internal/auth"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/config"
	"github.com/vrundupadhyay/payments/internal/platform/health"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
)

var version = "dev"

func main() {
	genKeys := flag.Bool("gen-keys", false, "generate Ed25519 dev keys under secrets/ and exit")
	healthcheck := flag.Bool("healthcheck", false, "probe local /readyz and exit")
	runMigrate := flag.Bool("migrate", false, "apply embedded auth migrations and exit")
	flag.Parse()

	if *genKeys {
		if err := authn.GenerateDevKeypair("secrets"); err != nil {
			fmt.Fprintf(os.Stderr, "generate dev keys: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("generated secrets/dev-private.pem and secrets/dev-public.pem")
		return
	}

	l := config.New()
	env := l.OneOf("APP_ENV", "dev", "dev", "prod")
	addr := l.String("HTTP_ADDR", ":8082")
	if *healthcheck {
		if err := health.RunCheck(addr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	otelEndpoint := l.String("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	kid := l.String("JWT_KID", "dev-1")
	var dsn, privSpec, pubSpec string
	if env == "prod" {
		dsn = l.Required("DB_DSN")
		if !*runMigrate {
			privSpec = l.Required("AUTH_PRIVATE_KEY")
			pubSpec = l.Required("JWT_PUBLIC_KEY")
		}
	} else {
		dsn = l.String("DB_DSN", "postgres://payments:payments@localhost:5433/auth?sslmode=disable")
		privSpec = l.String("AUTH_PRIVATE_KEY", "secrets/dev-private.pem")
		pubSpec = l.String("JWT_PUBLIC_KEY", "secrets/dev-public.pem")
	}
	logger := logging.New(env, "auth", version)
	if err := l.Err(); err != nil {
		logger.Error("invalid config", "err", err)
		os.Exit(1)
	}
	if *runMigrate {
		if err := db.MigrateService(dsn, "auth"); err != nil {
			logger.Error("auth migration failed", "err", err)
			os.Exit(1)
		}
		logger.Info("auth migrations applied")
		return
	}

	privKey, err := authn.LoadPrivateKey(privSpec)
	if err != nil {
		logger.Error("load AUTH_PRIVATE_KEY", "err", err)
		os.Exit(1)
	}
	pubKey, err := authn.LoadPublicKey(pubSpec)
	if err != nil {
		logger.Error("load JWT_PUBLIC_KEY", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownOTel, err := telemetry.Init(ctx, "auth", env, otelEndpoint)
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
		logger.Error("connect auth postgres", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	hasher := authn.NewPasswordHasher(6)
	signer := authn.NewSigner(privKey, kid, 15*time.Minute)
	verifier := authn.NewVerifier(pubKey)
	svc := auth.NewService(pool, hasher, signer)

	hm := health.NewManager(health.DrainDelayFromEnv())
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", hm.HealthzHandler())
	mux.HandleFunc("GET /readyz", hm.ReadyzHandler(pool.Ping))
	mux.Handle("GET /metrics", telemetry.MetricsHandler())
	auth.NewHandler(svc, verifier, logger).Register(mux)

	srv := &http.Server{
		Addr:              addr,
		Handler:           httpx.ChainObserved("auth", mux, logger),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("auth server listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("auth server error", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
	}

	logger.Info("auth server draining before shutdown", "delay", hm.DrainDelay())
	hm.WaitDrain()
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		logger.LogAttrs(shutCtx, slog.LevelWarn, "shutdown error", slog.Any("err", err))
	}
}
