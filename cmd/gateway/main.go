package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/vrundupadhyay/payments/internal/gateway"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/config"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
	"github.com/vrundupadhyay/payments/internal/platform/ratelimit"
	redisx "github.com/vrundupadhyay/payments/internal/platform/redis"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
	"github.com/vrundupadhyay/payments/internal/wallet/walletclient"
)

func main() {
	l := config.New()
	env := l.OneOf("APP_ENV", "dev", "dev", "prod")
	addr := l.String("HTTP_ADDR", ":8080")
	metricsAddr := l.String("METRICS_ADDR", ":9080")
	otelEndpoint := l.String("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	authURL := l.String("AUTH_URL", "http://localhost:8082")
	transferURL := l.String("TRANSFER_URL", "http://localhost:8083")
	walletGRPC := l.String("WALLET_GRPC_ADDR", "localhost:9081")
	redisAddr := l.String("REDIS_ADDR", "localhost:6379")
	originsRaw := l.String("CORS_ORIGINS", "http://localhost:3000")
	var pubKeySpec string
	if env == "prod" {
		pubKeySpec = l.Required("JWT_PUBLIC_KEY")
	} else {
		pubKeySpec = l.String("JWT_PUBLIC_KEY", "secrets/dev-public.pem")
	}
	logger := logging.New(env, "gateway", "0.1.0")
	if err := l.Err(); err != nil {
		logger.Error("invalid config", "err", err)
		os.Exit(1)
	}

	pubKey, err := authn.LoadPublicKey(pubKeySpec)
	if err != nil {
		logger.Error("load JWT_PUBLIC_KEY", "err", err)
		os.Exit(1)
	}
	verifier := authn.NewVerifier(pubKey)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownOTel, err := telemetry.Init(ctx, "gateway", env, otelEndpoint)
	if err != nil {
		logger.Error("init telemetry", "err", err)
		os.Exit(1)
	}
	defer func() {
		tCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownOTel(tCtx)
	}()

	var limiter *ratelimit.Limiter
	if rc, rErr := redisx.NewClient(ctx, redisAddr); rErr != nil {
		logger.Warn("redis unavailable; rate limiter failing open", "addr", redisAddr, "err", rErr)
		limiter = ratelimit.NewLimiter(nil, logger)
	} else {
		defer func() { _ = rc.Close() }()
		limiter = ratelimit.NewLimiter(rc, logger)
	}

	conn, err := walletclient.NewDialConn(walletGRPC)
	if err != nil {
		logger.Error("dial wallet grpc", "err", err)
		os.Exit(1)
	}
	defer func() { _ = conn.Close() }()

	srvLogic, err := gateway.NewServer(authURL, transferURL, walletclient.NewClient(conn), verifier, limiter, logger, strings.Split(originsRaw, ","))
	if err != nil {
		logger.Error("create gateway server", "err", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           srvLogic.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	opsMux := http.NewServeMux()
	opsMux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	opsMux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	opsMux.Handle("GET /metrics", telemetry.MetricsHandler())
	opsSrv := &http.Server{
		Addr:              metricsAddr,
		Handler:           opsMux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 2)
	go func() {
		logger.Info("gateway listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	go func() {
		logger.Info("gateway metrics listening", "addr", metricsAddr)
		if err := opsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("gateway error", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
	}

	logger.Info("gateway shutting down")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = opsSrv.Shutdown(shutCtx)
	if err := srv.Shutdown(shutCtx); err != nil {
		logger.LogAttrs(shutCtx, slog.LevelWarn, "shutdown error", slog.Any("err", err))
	}
}
