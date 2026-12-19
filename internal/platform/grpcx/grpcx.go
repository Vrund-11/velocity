package grpcx

import (
	"context"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
)

const (
	RequestIDMeta     = "x-request-id"
	AuthorizationMeta = "authorization"
	IdempotencyMeta   = "idempotency-key"
)

// ToStatus maps apperr.Error into gRPC status + structured errdetails.
func ToStatus(err error) error {
	if err == nil {
		return nil
	}
	ae, ok := apperr.As(err)
	if !ok {
		return status.Error(codes.Internal, "internal server error")
	}

	var code codes.Code
	switch ae.Status {
	case 400:
		code = codes.InvalidArgument
	case 401:
		code = codes.Unauthenticated
	case 403:
		code = codes.PermissionDenied
	case 404:
		code = codes.NotFound
	case 409:
		code = codes.AlreadyExists
	case 422:
		if len(ae.Details) > 0 {
			code = codes.InvalidArgument
		} else {
			code = codes.FailedPrecondition
		}
	default:
		code = codes.Internal
	}

	st := status.New(code, ae.Message)
	if len(ae.Details) > 0 {
		br := &errdetails.BadRequest{}
		for f, desc := range ae.Details {
			br.FieldViolations = append(br.FieldViolations, &errdetails.BadRequest_FieldViolation{
				Field:       f,
				Description: desc,
			})
		}
		if stWith, wErr := st.WithDetails(br); wErr == nil {
			st = stWith
		}
	} else {
		ei := &errdetails.ErrorInfo{Reason: ae.Code}
		if stWith, wErr := st.WithDetails(ei); wErr == nil {
			st = stWith
		}
	}
	return st.Err()
}

// FromError reconstructs an *apperr.Error from a gRPC status error.
func FromError(err error) error {
	if err == nil {
		return nil
	}
	st, ok := status.FromError(err)
	if !ok {
		return apperr.Internal(err)
	}
	reason := ""
	details := map[string]string{}
	for _, d := range st.Details() {
		switch det := d.(type) {
		case *errdetails.BadRequest:
			for _, fv := range det.FieldViolations {
				details[fv.Field] = fv.Description
			}
		case *errdetails.ErrorInfo:
			reason = det.Reason
		}
	}

	switch st.Code() {
	case codes.NotFound:
		if reason == "" {
			reason = "not_found"
		}
		return apperr.NotFound(reason, st.Message())
	case codes.AlreadyExists:
		if reason == "" {
			reason = "conflict"
		}
		return apperr.Conflict(reason, st.Message())
	case codes.Unauthenticated:
		if reason == "" {
			reason = "unauthenticated"
		}
		return apperr.Unauthenticated(reason, st.Message())
	case codes.PermissionDenied:
		if reason == "" {
			reason = "forbidden"
		}
		return apperr.Forbidden(reason, st.Message())
	case codes.InvalidArgument:
		if len(details) > 0 {
			return apperr.Validation(st.Message(), details)
		}
		if reason == "" {
			reason = "invalid_argument"
		}
		return apperr.BadRequest(reason, st.Message())
	case codes.FailedPrecondition:
		if reason == "" {
			reason = "rule_error"
		}
		return apperr.Rule(reason, st.Message())
	default:
		return apperr.Internal(err)
	}
}

func UnaryRequestID() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if md, ok := metadata.FromIncomingContext(ctx); ok {
			if vals := md.Get(RequestIDMeta); len(vals) > 0 && vals[0] != "" {
				ctx = logging.WithRequestID(ctx, vals[0])
			}
		}
		return handler(ctx, req)
	}
}

func UnaryLogging(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		st := status.Code(err)
		if err != nil {
			logger.WarnContext(ctx, "grpc call failed", "method", info.FullMethod, "code", st.String(), "duration_ms", time.Since(start).Milliseconds(), "err", err)
		} else {
			logger.InfoContext(ctx, "grpc call", "method", info.FullMethod, "code", st.String(), "duration_ms", time.Since(start).Milliseconds())
		}
		return resp, err
	}
}

func UnaryRecover(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if rec := recover(); rec != nil {
				logger.ErrorContext(ctx, "grpc panic recovered", "method", info.FullMethod, "panic", rec, "stack", string(debug.Stack()))
				err = status.Error(codes.Internal, "internal server error")
			}
		}()
		return handler(ctx, req)
	}
}

func UnaryErrors() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		if err != nil {
			if _, ok := status.FromError(err); ok {
				return nil, err
			}
			return nil, ToStatus(err)
		}
		return resp, nil
	}
}

func isPublicGRPCMethod(fullMethod string) bool {
	return strings.HasPrefix(fullMethod, "/grpc.health.v1.Health/") ||
		strings.HasPrefix(fullMethod, "/grpc.reflection.") ||
		strings.HasPrefix(fullMethod, "/wallet.v1.HoldService/")
}

func UnaryAuth(v *authn.Verifier) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if isPublicGRPCMethod(info.FullMethod) {
			return handler(ctx, req)
		}
		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "missing metadata authorization")
		}
		vals := md.Get(AuthorizationMeta)
		if len(vals) == 0 {
			return nil, status.Error(codes.Unauthenticated, "authorization token required")
		}
		tok, ok := authn.ExtractBearer(vals[0])
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "invalid authorization bearer format")
		}
		caller, err := v.Verify(tok)
		if err != nil {
			return nil, ToStatus(err)
		}
		ctx = authn.WithRawToken(authn.WithCaller(ctx, caller), tok)
		return handler(ctx, req)
	}
}
