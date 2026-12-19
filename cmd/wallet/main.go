package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	grpchealth "google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/reflection"

	"github.com/vrundupadhyay/payments/db"
	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/config"
	"github.com/vrundupadhyay/payments/internal/platform/grpcx"
	"github.com/vrundupadhyay/payments/internal/platform/health"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/idempotency"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
	"github.com/vrundupadhyay/payments/internal/platform/mtls"
	"github.com/vrundupadhyay/payments/internal/platform/natsx"
	"github.com/vrundupadhyay/payments/internal/platform/outbox"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	redisx "github.com/vrundupadhyay/payments/internal/platform/redis"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
	"github.com/vrundupadhyay/payments/internal/wallet"
)

var version = "dev"

func newMux(logger *slog.Logger, pingFn func(context.Context) error, handler *wallet.Handler, hms ...*health.Manager) http.Handler {
	var hm *health.Manager
	if len(hms) > 0 && hms[0] != nil {
		hm = hms[0]
	} else {
		hm = health.NewManager(0)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", hm.HealthzHandler())
	mux.HandleFunc("GET /readyz", hm.ReadyzHandler(pingFn))
	mux.Handle("GET /metrics", telemetry.MetricsHandler())
	if handler != nil {
		handler.Register(mux)
	}
	return httpx.ChainObserved("wallet", mux, logger)
}

func run(ctx context.Context, env, addr, grpcAddr, opsAddr, dsn, redisAddr, natsURL, pubKeySpec, mtlsCA, mtlsCert, mtlsKey string, maxConns int32, logger *slog.Logger) error {
	pool, err := postgres.NewPool(ctx, dsn, maxConns)
	if err != nil {
		return err
	}
	defer pool.Close()
	go postgres.ObservePoolStats(ctx, pool, "wallet", "main")

	reportsPool, err := postgres.NewReportsPool(ctx, dsn, 4)
	if err != nil {
		return err
	}
	defer reportsPool.Close()
	go postgres.ObservePoolStats(ctx, reportsPool, "wallet", "reports")

	var cache *redisx.Cache
	if rClient, rErr := redisx.NewClient(ctx, redisAddr); rErr != nil {
		logger.Warn("redis unavailable at startup; idempotency failing open to postgres", "addr", redisAddr, "err", rErr)
	} else {
		defer func() { _ = rClient.Close() }()
		cache = redisx.NewIdempotencyCache(rClient, logger, time.Hour)
	}

	if natsURL != "" {
		if nc, js, nErr := natsx.Connect(natsURL); nErr != nil {
			logger.Warn("nats unavailable; outbox relay disabled", "url", natsURL, "err", nErr)
		} else {
			defer nc.Close()
			if sErr := natsx.EnsureStreams(ctx, js); sErr != nil {
				logger.Warn("ensure nats streams failed", "err", sErr)
			}
			relay := outbox.NewRelay(pool, js, logger, "wallet")
			go func() { _ = relay.Run(ctx) }()
		}
	}

	idemStore := idempotency.NewStore(pool, cache, logger)
	pgStore := wallet.NewPGStore(pool).WithReportsPool(reportsPool)
	svc := wallet.NewService(pgStore)
	go wallet.StartReconciler(ctx, reportsPool, logger)
	h := wallet.NewHandler(svc, logger, idemStore.Middleware)

	hm := health.NewManager(health.DrainDelayFromEnv())
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           newMux(logger, pool.Ping, h, hm),
		ReadHeaderTimeout: 5 * time.Second,
	}

	var opsServer *http.Server
	if opsAddr != "" {
		opsMux := http.NewServeMux()
		opsMux.HandleFunc("/debug/pprof/", pprof.Index)
		opsMux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		opsMux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		opsMux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		opsMux.HandleFunc("/debug/pprof/trace", pprof.Trace)
		var opsTLS *tls.Config
		if mtlsCA != "" && mtlsCert != "" && mtlsKey != "" {
			opsTLS, err = mtls.ServerTLSConfig(mtlsCA, mtlsCert, mtlsKey, "ops")
			if err != nil {
				return err
			}
		}
		opsServer = &http.Server{
			Addr:              opsAddr,
			Handler:           opsMux,
			TLSConfig:         opsTLS,
			ReadHeaderTimeout: 5 * time.Second,
		}
	}

	var grpcSrv *grpc.Server
	var grpcLn net.Listener
	if grpcAddr != "" {
		pubKey, err := authn.LoadPublicKey(pubKeySpec)
		if err != nil {
			return err
		}
		verifier := authn.NewVerifier(pubKey)
		grpcLn, err = net.Listen("tcp", grpcAddr)
		if err != nil {
			return err
		}
		serverOpts := []grpc.ServerOption{
			grpc.KeepaliveParams(keepalive.ServerParameters{
				MaxConnectionAge:      30 * time.Second,
				MaxConnectionAgeGrace: 5 * time.Second,
			}),
			grpc.StatsHandler(otelgrpc.NewServerHandler()),
			grpc.ChainUnaryInterceptor(
				grpcx.UnaryRequestID(),
				grpcx.UnaryLogging(logger),
				grpcx.UnaryRecover(logger),
				grpcx.UnaryErrors(),
				grpcx.UnaryAuth(verifier),
			),
		}
		if mtlsCA != "" && mtlsCert != "" && mtlsKey != "" {
			srvTLS, err := mtls.ServerTLSConfig(mtlsCA, mtlsCert, mtlsKey, "gateway", "transfer", "ops")
			if err != nil {
				return err
			}
			serverOpts = append(serverOpts, grpc.Creds(credentials.NewTLS(srvTLS)))
		}
		grpcSrv = grpc.NewServer(serverOpts...)
		walletv1.RegisterWalletServiceServer(grpcSrv, wallet.NewGRPCServer(svc, idemStore, logger))
		walletv1.RegisterHoldServiceServer(grpcSrv, wallet.NewHoldGRPCServer(pgStore))
		hs := grpchealth.NewServer()
		hs.SetServingStatus("", grpc_health_v1.HealthCheckResponse_SERVING)
		grpc_health_v1.RegisterHealthServer(grpcSrv, hs)
		if env == "dev" {
			reflection.Register(grpcSrv)
		}
	}

	errCh := make(chan error, 3)
	go func() {
		logger.Info("wallet http listening", "addr", httpServer.Addr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	if opsServer != nil {
		go func() {
			logger.Info("wallet pprof/ops listening", "addr", opsServer.Addr, "mtls", opsServer.TLSConfig != nil)
			var oErr error
			if opsServer.TLSConfig != nil {
				oErr = opsServer.ListenAndServeTLS("", "")
			} else {
				oErr = opsServer.ListenAndServe()
			}
			if oErr != nil && !errors.Is(oErr, http.ErrServerClosed) {
				errCh <- oErr
			}
		}()
	}
	if grpcSrv != nil {
		go func() {
			logger.Info("wallet grpc listening", "addr", grpcAddr)
			if err := grpcSrv.Serve(grpcLn); err != nil {
				errCh <- err
			}
		}()
	}

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	logger.Info("draining before shutdown", "delay", hm.DrainDelay())
	hm.WaitDrain()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if grpcSrv != nil {
		done := make(chan struct{})
		go func() {
			grpcSrv.GracefulStop()
			close(done)
		}()
		select {
		case <-done:
		case <-shutdownCtx.Done():
			grpcSrv.Stop()
		}
	}

	if opsServer != nil {
		_ = opsServer.Shutdown(shutdownCtx)
	}
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Warn("graceful shutdown failed", "err", err)
		return err
	}
	logger.Info("server stopped")
	return nil
}

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe local /readyz and exit")
	runMigrate := flag.Bool("migrate", false, "apply embedded wallet migrations and exit")
	flag.Parse()

	l := config.New()
	env := l.OneOf("APP_ENV", "dev", "dev", "prod")
	addr := l.String("HTTP_ADDR", ":8081")
	if *healthcheck {
		if err := health.RunCheck(addr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	otelEndpoint := l.String("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	grpcAddr := l.String("GRPC_ADDR", ":9081")
	opsAddr := l.String("OPS_ADDR", "")
	mtlsCA := l.String("MTLS_CA_CERT", "")
	mtlsCert := l.String("MTLS_CERT", "")
	mtlsKey := l.String("MTLS_KEY", "")
	redisAddr := l.String("REDIS_ADDR", "localhost:6379")
	natsURL := l.String("NATS_URL", "nats://localhost:4222")
	maxConns := config.Parse(l, "DB_MAX_CONNS", int32(20), func(s string) (int32, error) {
		n, err := strconv.ParseInt(s, 10, 32)
		return int32(n), err
	})
	var dsn, pubKeySpec string
	if env == "prod" {
		dsn = l.Required("DB_DSN")
		if !*runMigrate {
			pubKeySpec = l.Required("JWT_PUBLIC_KEY")
		}
	} else {
		dsn = l.String("DB_DSN", "postgres://payments:payments@localhost:5433/wallet?sslmode=disable")
		pubKeySpec = l.String("JWT_PUBLIC_KEY", "secrets/dev-public.pem")
	}
	logger := logging.New(env, "wallet", version)
	if err := l.Err(); err != nil {
		logger.Error("invalid configuration", "err", err)
		os.Exit(1)
	}
	if *runMigrate {
		if err := db.MigrateService(dsn, "wallet"); err != nil {
			logger.Error("wallet migration failed", "err", err)
			os.Exit(1)
		}
		logger.Info("wallet migrations applied")
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownOTel, err := telemetry.Init(ctx, "wallet", env, otelEndpoint)
	if err != nil {
		logger.Error("init telemetry", "err", err)
		os.Exit(1)
	}
	defer func() {
		tCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownOTel(tCtx)
	}()

	if err := run(ctx, env, addr, grpcAddr, opsAddr, dsn, redisAddr, natsURL, pubKeySpec, mtlsCA, mtlsCert, mtlsKey, maxConns, logger); err != nil {
		logger.Error("server exited with error", "err", err)
		os.Exit(1)
	}
}
