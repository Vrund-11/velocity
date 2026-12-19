package walletclient

import (
	"context"
	"crypto/tls"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/grpcx"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
)

var idempotentReads = map[string]bool{
	"/wallet.v1.WalletService/GetWallet":  true,
	"/wallet.v1.WalletService/GetBalance": true,
	"/wallet.v1.WalletService/GetEntries": true,
}

func IsRetryableReadMethod(fullMethod string) bool {
	return idempotentReads[fullMethod]
}

// NewDialConn dials target with default 3s deadline, metadata propagation, and read-only retries.
func NewDialConn(target string, extraOpts ...grpc.DialOption) (*grpc.ClientConn, error) {
	return NewDialConnTLS(target, nil, extraOpts...)
}

// NewDialConnTLS dials target using optional TLS 1.3 mTLS credentials.
func NewDialConnTLS(target string, tlsCfg *tls.Config, extraOpts ...grpc.DialOption) (*grpc.ClientConn, error) {
	creds := insecure.NewCredentials()
	if tlsCfg != nil {
		creds = credentials.NewTLS(tlsCfg)
	}
	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(creds),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler()),
		grpc.WithChainUnaryInterceptor(
			deadlineInterceptor(3*time.Second),
			metadataForwardInterceptor(),
			readOnlyRetryInterceptor(3),
		),
	}
	opts = append(opts, extraOpts...)
	return grpc.NewClient(target, opts...)
}

func NewClient(conn *grpc.ClientConn) walletv1.WalletServiceClient {
	return walletv1.NewWalletServiceClient(conn)
}

func NewHoldClient(conn *grpc.ClientConn) walletv1.HoldServiceClient {
	return walletv1.NewHoldServiceClient(conn)
}

func deadlineInterceptor(d time.Duration) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, d)
			defer cancel()
		}
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

func metadataForwardInterceptor() grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if reqID := logging.RequestID(ctx); reqID != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, grpcx.RequestIDMeta, reqID)
		}
		if tok := authn.RawTokenFromContext(ctx); tok != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, grpcx.AuthorizationMeta, "Bearer "+tok)
		}
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

func readOnlyRetryInterceptor(maxAttempts int) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if !IsRetryableReadMethod(method) {
			return invoker(ctx, method, req, reply, cc, opts...)
		}
		var err error
		for attempt := range maxAttempts {
			err = invoker(ctx, method, req, reply, cc, opts...)
			if err == nil {
				return nil
			}
			code := status.Code(err)
			if code != codes.Unavailable && code != codes.Aborted {
				return err
			}
			if attempt < maxAttempts-1 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Duration(25*(attempt+1)) * time.Millisecond):
				}
			}
		}
		return err
	}
}
