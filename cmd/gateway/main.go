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
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vrundupadhyay/payments/internal/gateway"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/config"
	"github.com/vrundupadhyay/payments/internal/platform/health"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
	"github.com/vrundupadhyay/payments/internal/platform/ratelimit"
	redisx "github.com/vrundupadhyay/payments/internal/platform/redis"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
	"github.com/vrundupadhyay/payments/internal/wallet/walletclient"
)

var version = "dev"

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe local /readyz and exit")
	flag.Parse()

	l := config.New()
	env := l.OneOf("APP_ENV", "dev", "dev", "prod")
	addr := l.String("HTTP_ADDR", ":8080")
	metricsAddr := l.String("METRICS_ADDR", ":9080")
	if *healthcheck {
		if err := health.RunCheck(metricsAddr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	otelEndpoint := l.String("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	authURL := l.String("AUTH_URL", "http://localhost:8082")
	transferURL := l.String("TRANSFER_URL", "http://localhost:8083")
	walletHTTPURL := l.String("WALLET_HTTP_URL", "http://localhost:8081")
	webhookURL := l.String("WEBHOOK_URL", "http://localhost:8085")
	walletGRPC := l.String("WALLET_GRPC_ADDR", "localhost:9081")
	redisAddr := l.String("REDIS_ADDR", "localhost:6379")
	originsRaw := l.String("CORS_ORIGINS", "http://localhost:3000")
	authRate := config.Parse(l, "RATE_LIMIT_AUTH_PER_MIN", 20, strconv.Atoi)
	userRate := config.Parse(l, "RATE_LIMIT_USER_PER_MIN", 120, strconv.Atoi)
	var pubKeySpec string
	if env == "prod" {
		pubKeySpec = l.Required("JWT_PUBLIC_KEY")
	} else {
		pubKeySpec = l.String("JWT_PUBLIC_KEY", "secrets/dev-public.pem")
	}
	logger := logging.New(env, "gateway", version)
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
	srvLogic.SetAuthRateLimit(authRate)
	srvLogic.SetUserRateLimit(userRate)
	if err := srvLogic.SetExtraUpstreams(walletHTTPURL, webhookURL); err != nil {
		logger.Error("configure extra gateway upstreams", "err", err)
		os.Exit(1)
	}

	hm := health.NewManager(health.DrainDelayFromEnv())
	srv := &http.Server{
		Addr:              addr,
		Handler:           srvLogic.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	opsMux := http.NewServeMux()
	opsMux.HandleFunc("GET /healthz", hm.HealthzHandler())
	opsMux.HandleFunc("GET /readyz", hm.ReadyzHandler(nil))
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

	logger.Info("gateway draining before shutdown", "delay", hm.DrainDelay())
	hm.WaitDrain()
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = opsSrv.Shutdown(shutCtx)
	if err := srv.Shutdown(shutCtx); err != nil {
		logger.LogAttrs(shutCtx, slog.LevelWarn, "shutdown error", slog.Any("err", err))
	}
}
