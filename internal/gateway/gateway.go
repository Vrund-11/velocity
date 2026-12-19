package gateway

import (
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"

	"google.golang.org/grpc/metadata"

	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/grpcx"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/logging"
	"github.com/vrundupadhyay/payments/internal/platform/ratelimit"
)

const gatewayBodyLimitBytes = 64 << 10 // 64KB public edge cap

// CORSMiddleware restricts origins to an explicit allowlist.
func CORSMiddleware(allowedOrigins []string) func(http.Handler) http.Handler {
	allow := map[string]bool{}
	for _, o := range allowedOrigins {
		allow[strings.TrimSpace(o)] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin != "" && allow[origin] {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Request-ID")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// BodyLimit caps incoming request body size cleanly at the gateway edge.
func BodyLimit(maxBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			}
			next.ServeHTTP(w, r)
		})
	}
}

type Server struct {
	authURL   *url.URL
	wallet    walletv1.WalletServiceClient
	verifier  *authn.Verifier
	limiter   *ratelimit.Limiter
	logger    *slog.Logger
	origins   []string
	authProxy *httputil.ReverseProxy
}

func NewServer(authBaseURL string, wc walletv1.WalletServiceClient, verifier *authn.Verifier, limiter *ratelimit.Limiter, logger *slog.Logger, allowedOrigins []string) (*Server, error) {
	u, err := url.Parse(authBaseURL)
	if err != nil {
		return nil, err
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(u)
			pr.SetXForwarded()
			if reqID := logging.RequestID(pr.In.Context()); reqID != "" {
				pr.Out.Header.Set("X-Request-ID", reqID)
			}
		},
	}
	return &Server{
		authURL:   u,
		wallet:    wc,
		verifier:  verifier,
		limiter:   limiter,
		logger:    logger,
		origins:   allowedOrigins,
		authProxy: proxy,
	}, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	authRateMW := s.limiter.Middleware(20, 20, ratelimit.ClientIPKey)
	mux.Handle("/v1/auth/", authRateMW(s.authProxy))

	authMW := authn.HTTPMiddleware(s.verifier, s.logger)
	userRateMW := s.limiter.Middleware(120, 120, ratelimit.CallerOrIPKey)
	protect := func(fn http.HandlerFunc) http.Handler {
		return authMW(userRateMW(fn))
	}

	mux.Handle("POST /v1/wallets", protect(s.createWallet))
	mux.Handle("GET /v1/wallets/{id}", protect(s.getWallet))
	mux.Handle("GET /v1/wallets/{id}/balance", protect(s.getBalance))
	mux.Handle("POST /v1/wallets/{id}/deposits", protect(s.deposit))
	mux.Handle("GET /v1/wallets/{id}/entries", protect(s.getEntries))
	mux.Handle("POST /v1/transfers", protect(s.transfer))

	return httpx.Chain(CORSMiddleware(s.origins)(BodyLimit(gatewayBodyLimitBytes)(mux)), s.logger)
}

func (s *Server) createWallet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		Currency string `json:"currency"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, s.logger, err)
		return
	}
	resp, err := s.wallet.CreateWallet(r.Context(), &walletv1.CreateWalletRequest{
		Name:     req.Name,
		Currency: req.Currency,
	})
	if err != nil {
		httpx.Error(w, r, s.logger, grpcx.FromError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, walletToJSON(resp.GetWallet()))
}

func (s *Server) getWallet(w http.ResponseWriter, r *http.Request) {
	resp, err := s.wallet.GetWallet(r.Context(), &walletv1.GetWalletRequest{Id: r.PathValue("id")})
	if err != nil {
		httpx.Error(w, r, s.logger, grpcx.FromError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, walletToJSON(resp.GetWallet()))
}

func (s *Server) getBalance(w http.ResponseWriter, r *http.Request) {
	resp, err := s.wallet.GetBalance(r.Context(), &walletv1.GetBalanceRequest{WalletId: r.PathValue("id")})
	if err != nil {
		httpx.Error(w, r, s.logger, grpcx.FromError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"wallet_id": resp.GetWalletId(),
		"currency":  resp.GetCurrency(),
		"balance":   resp.GetBalance(),
	})
}

func (s *Server) deposit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Amount      int64  `json:"amount"`
		ReferenceID string `json:"reference_id"`
		Description string `json:"description"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, s.logger, err)
		return
	}
	ctx := r.Context()
	if ik := r.Header.Get("Idempotency-Key"); ik != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, grpcx.IdempotencyMeta, ik)
	}
	resp, err := s.wallet.Deposit(ctx, &walletv1.DepositRequest{
		WalletId:    r.PathValue("id"),
		Amount:      req.Amount,
		ReferenceId: req.ReferenceID,
		Description: req.Description,
	})
	if err != nil {
		httpx.Error(w, r, s.logger, grpcx.FromError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"transaction_id": resp.GetTransactionId(),
		"wallet_id":      resp.GetWalletId(),
		"amount":         resp.GetAmount(),
		"currency":       resp.GetCurrency(),
		"reference_id":   resp.GetReferenceId(),
		"balance":        resp.GetBalance(),
	})
}

func (s *Server) getEntries(w http.ResponseWriter, r *http.Request) {
	var limit int32 = 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			httpx.Error(w, r, s.logger, apperr.Validation("invalid limit", map[string]string{"limit": "must be positive integer"}))
			return
		}
		limit = int32(n)
	}
	resp, err := s.wallet.GetEntries(r.Context(), &walletv1.GetEntriesRequest{
		WalletId: r.PathValue("id"),
		Limit:    limit,
		Cursor:   r.URL.Query().Get("cursor"),
	})
	if err != nil {
		httpx.Error(w, r, s.logger, grpcx.FromError(err))
		return
	}
	entries := make([]map[string]any, 0, len(resp.GetEntries()))
	for _, e := range resp.GetEntries() {
		entries = append(entries, map[string]any{
			"id":             e.GetId(),
			"transaction_id": e.GetTransactionId(),
			"direction":      e.GetDirection(),
			"amount":         e.GetAmount(),
			"currency":       e.GetCurrency(),
			"created_at":     e.GetCreatedAt().AsTime(),
		})
	}
	out := map[string]any{"entries": entries}
	if resp.GetNextCursor() != "" {
		out["next_cursor"] = resp.GetNextCursor()
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (s *Server) transfer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FromWalletID string `json:"from_wallet_id"`
		ToWalletID   string `json:"to_wallet_id"`
		Amount       int64  `json:"amount"`
		Description  string `json:"description"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, s.logger, err)
		return
	}
	ctx := r.Context()
	if ik := r.Header.Get("Idempotency-Key"); ik != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, grpcx.IdempotencyMeta, ik)
	}
	resp, err := s.wallet.Transfer(ctx, &walletv1.TransferRequest{
		FromWalletId: req.FromWalletID,
		ToWalletId:   req.ToWalletID,
		Amount:       req.Amount,
		Description:  req.Description,
	})
	if err != nil {
		httpx.Error(w, r, s.logger, grpcx.FromError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"transaction_id": resp.GetTransactionId(),
		"from_wallet_id": resp.GetFromWalletId(),
		"to_wallet_id":   resp.GetToWalletId(),
		"amount":         resp.GetAmount(),
		"currency":       resp.GetCurrency(),
		"description":    resp.GetDescription(),
		"created_at":     resp.GetCreatedAt().AsTime(),
	})
}

func walletToJSON(w *walletv1.Wallet) map[string]any {
	if w == nil {
		return map[string]any{}
	}
	return map[string]any{
		"id":         w.GetId(),
		"owner_id":   w.GetOwnerId(),
		"name":       w.GetName(),
		"currency":   w.GetCurrency(),
		"created_at": w.GetCreatedAt().AsTime(),
	}
}
