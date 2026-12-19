package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/vrundupadhyay/payments/internal/platform/config"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/idempotency"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	redisx "github.com/vrundupadhyay/payments/internal/platform/redis"
	"github.com/vrundupadhyay/payments/internal/wallet"
)

func newMux(logger *slog.Logger, pingFn func(context.Context) error, handler *wallet.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if pingFn == nil {
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not ready"})
			return
		}
		if err := pingFn(r.Context()); err != nil {
			logger.WarnContext(r.Context(), "readiness ping failed", "err", err)
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not ready"})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	if handler != nil {
		handler.Register(mux)
	}
	return httpx.Chain(mux, logger)
}

func run(ctx context.Context, addr, dsn, redisAddr string, maxConns int32, logger *slog.Logger) error {
	pool, err := postgres.NewPool(ctx, dsn, maxConns)
	if err != nil {
		return err
	}
	defer pool.Close()

	var cache *redisx.Cache
	if rClient, rErr := redisx.NewClient(ctx, redisAddr); rErr != nil {
		logger.Warn("redis unavailable at startup; idempotency failing open to postgres", "addr", redisAddr, "err", rErr)
	} else {
		defer func() { _ = rClient.Close() }()
		cache = redisx.NewIdempotencyCache(rClient, logger, time.Hour)
	}

	idemStore := idempotency.NewStore(pool, cache, logger)
	svc := wallet.NewService(wallet.NewPGStore(pool))
	h := wallet.NewHandler(svc, logger, idemStore.Middleware)
	server := &http.Server{
		Addr:              addr,
		Handler:           newMux(logger, pool.Ping, h),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("wallet server listening", "addr", server.Addr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			return err
		}
	case <-ctx.Done():
	}

	logger.Info("shutting down gracefully")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Warn("graceful shutdown failed", "err", err)
		return err
	}
	logger.Info("server stopped")
	return nil
}

func main() {
	l := config.New()
	env := l.OneOf("APP_ENV", "dev", "dev", "prod")
	addr := l.String("HTTP_ADDR", ":8081")
	redisAddr := l.String("REDIS_ADDR", "localhost:6379")
	maxConns := config.Parse(l, "DB_MAX_CONNS", int32(20), func(s string) (int32, error) {
		n, err := strconv.ParseInt(s, 10, 32)
		return int32(n), err
	})
	var dsn string
	if env == "prod" {
		dsn = l.Required("DB_DSN")
	} else {
		dsn = l.String("DB_DSN", "postgres://payments:payments@localhost:5433/wallet?sslmode=disable")
	}
	logger := logging.New(env, "wallet", "0.1.0")
	if err := l.Err(); err != nil {
		logger.Error("invalid configuration", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, addr, dsn, redisAddr, maxConns, logger); err != nil {
		logger.Error("server exited with error", "err", err)
		os.Exit(1)
	}
}
