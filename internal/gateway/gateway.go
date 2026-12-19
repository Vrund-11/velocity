package gateway

import (
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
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

// ProxyBufferPool implements httputil.BufferPool backed by sync.Pool to eliminate per-request copy allocs.
type ProxyBufferPool struct {
	pool sync.Pool
}

// NewProxyBufferPool constructs a 32KiB reusable byte buffer pool for reverse proxies.
func NewProxyBufferPool() *ProxyBufferPool {
	return &ProxyBufferPool{
		pool: sync.Pool{
			New: func() any {
				b := make([]byte, 32*1024)
				return &b
			},
		},
	}
}

func (p *ProxyBufferPool) Get() []byte {
	return *p.pool.Get().(*[]byte)
}

func (p *ProxyBufferPool) Put(b []byte) {
	if cap(b) >= 32*1024 {
		buf := b[:32*1024]
		p.pool.Put(&buf)
	}
}

var sharedProxyPool = NewProxyBufferPool()

// SecurityHeaders attaches strict browser & transport defense headers to all gateway responses.
func SecurityHeaders() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			w.Header().Set("Content-Security-Policy", "default-src 'none'")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			next.ServeHTTP(w, r)
		})
	}
}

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
	authURL         *url.URL
	transferURL     *url.URL
	wallet          walletv1.WalletServiceClient
	verifier        *authn.Verifier
	limiter         *ratelimit.Limiter
	logger          *slog.Logger
	origins         []string
	authRateLimit   int
	userRateLimit   int
	authProxy       *httputil.ReverseProxy
	transferProxy   *httputil.ReverseProxy
	walletHTTPProxy *httputil.ReverseProxy
	webhookProxy    *httputil.ReverseProxy
}

func makeReverseProxy(target *url.URL) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport:  otelhttp.NewTransport(http.DefaultTransport),
		BufferPool: sharedProxyPool,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
			if reqID := logging.RequestID(pr.In.Context()); reqID != "" {
				pr.Out.Header.Set("X-Request-ID", reqID)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
			// Scrub internal dial host/port/IP details from public error payloads.
			httpx.WriteJSON(w, http.StatusBadGateway, map[string]any{
				"error": map[string]string{
					"code":    "upstream_unavailable",
					"message": "upstream service temporarily unavailable",
				},
			})
		},
	}
}

// SetExtraUpstreams configures optional Step 9 HTTP proxies (wallet statements & webhooks).
func (s *Server) SetExtraUpstreams(walletHTTPURL, webhookURL string) error {
	if walletHTTPURL != "" {
		wu, err := url.Parse(walletHTTPURL)
		if err != nil {
			return err
		}
		s.walletHTTPProxy = makeReverseProxy(wu)
	}
	if webhookURL != "" {
		hu, err := url.Parse(webhookURL)
		if err != nil {
			return err
		}
		s.webhookProxy = makeReverseProxy(hu)
	}
	return nil
}

// SetAuthRateLimit overrides the default 20 req/min auth edge rate limit.
func (s *Server) SetAuthRateLimit(perMin int) {
	if perMin > 0 {
		s.authRateLimit = perMin
	}
}

// SetUserRateLimit overrides the default 120 req/min authenticated caller rate limit.
func (s *Server) SetUserRateLimit(perMin int) {
	if perMin > 0 {
		s.userRateLimit = perMin
	}
}

func NewServer(authBaseURL, transferBaseURL string, wc walletv1.WalletServiceClient, verifier *authn.Verifier, limiter *ratelimit.Limiter, logger *slog.Logger, allowedOrigins []string) (*Server, error) {
	u, err := url.Parse(authBaseURL)
	if err != nil {
		return nil, err
	}
	tu, err := url.Parse(transferBaseURL)
	if err != nil {
		return nil, err
	}
	return &Server{
		authURL:       u,
		transferURL:   tu,
		wallet:        wc,
		verifier:      verifier,
		limiter:       limiter,
		logger:        logger,
		origins:       allowedOrigins,
		authRateLimit: 20,
		userRateLimit: 120,
		authProxy:     makeReverseProxy(u),
		transferProxy: makeReverseProxy(tu),
	}, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	authLimit := s.authRateLimit
	if authLimit <= 0 {
		authLimit = 20
	}
	authRateMW := s.limiter.Middleware(authLimit, authLimit, ratelimit.ClientIPKey)
	mux.Handle("/v1/auth/", authRateMW(s.authProxy))

	authMW := authn.HTTPMiddleware(s.verifier, s.logger)
	limit := s.userRateLimit
	if limit <= 0 {
		limit = 120
	}
	userRateMW := s.limiter.Middleware(limit, limit, ratelimit.CallerOrIPKey)
	protect := func(fn http.HandlerFunc) http.Handler {
		return authMW(userRateMW(fn))
	}

	mux.Handle("POST /v1/wallets", protect(s.createWallet))
	mux.Handle("GET /v1/wallets/{id}", protect(s.getWallet))
	mux.Handle("GET /v1/wallets/{id}/balance", protect(s.getBalance))
	mux.Handle("POST /v1/wallets/{id}/deposits", protect(s.deposit))
	mux.Handle("GET /v1/wallets/{id}/entries", protect(s.getEntries))
	mux.Handle("GET /v1/wallets/{id}/statement", protect(s.walletStatement))
	mux.Handle("POST /v1/fx/quotes", protect(s.quoteFX))
	mux.Handle("POST /v1/fx/convert", protect(s.convertFX))
	reviewMW := authn.RequireRole("reviewer", s.logger)
	mux.Handle("POST /v1/transfers", authMW(userRateMW(s.transferProxy)))
	mux.Handle("GET /v1/transfers/{id}", authMW(userRateMW(s.transferProxy)))
	mux.Handle("POST /v1/transfers/{id}/approve", authMW(reviewMW(userRateMW(s.transferProxy))))
	mux.Handle("POST /v1/transfers/{id}/reject", authMW(reviewMW(userRateMW(s.transferProxy))))
	if s.webhookProxy != nil {
		mux.Handle("POST /v1/webhooks", authMW(userRateMW(s.webhookProxy)))
		mux.Handle("GET /v1/webhooks/{id}/deliveries", authMW(userRateMW(s.webhookProxy)))
		mux.Handle("POST /v1/webhooks/deliveries/{id}/replay", authMW(userRateMW(s.webhookProxy)))
	}

	return httpx.ChainObserved("gateway", SecurityHeaders()(CORSMiddleware(s.origins)(BodyLimit(gatewayBodyLimitBytes)(mux))), s.logger)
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

func (s *Server) walletStatement(w http.ResponseWriter, r *http.Request) {
	if s.walletHTTPProxy == nil {
		httpx.Error(w, r, s.logger, apperr.Internal(nil))
		return
	}
	// Verify ownership over WalletService gRPC (404 on mismatch) before streaming statement CSV.
	if _, err := s.wallet.GetWallet(r.Context(), &walletv1.GetWalletRequest{Id: r.PathValue("id")}); err != nil {
		httpx.Error(w, r, s.logger, grpcx.FromError(err))
		return
	}
	s.walletHTTPProxy.ServeHTTP(w, r)
}

func (s *Server) quoteFX(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FromCurrency string `json:"from_currency"`
		ToCurrency   string `json:"to_currency"`
		Amount       int64  `json:"amount"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, s.logger, err)
		return
	}
	resp, err := s.wallet.QuoteFX(r.Context(), &walletv1.QuoteFXRequest{
		FromCurrency: req.FromCurrency,
		ToCurrency:   req.ToCurrency,
		Amount:       req.Amount,
	})
	if err != nil {
		httpx.Error(w, r, s.logger, grpcx.FromError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"quote_id":          resp.GetQuoteId(),
		"from_currency":     resp.GetFromCurrency(),
		"to_currency":       resp.GetToCurrency(),
		"source_amount":     resp.GetSourceAmount(),
		"fee_amount":        resp.GetFeeAmount(),
		"net_source_amount": resp.GetNetSourceAmount(),
		"target_amount":     resp.GetTargetAmount(),
		"rate_scaled":       resp.GetRateScaled(),
		"fee_bps":           resp.GetFeeBps(),
		"expires_at":        resp.GetExpiresAt().AsTime(),
	})
}

func (s *Server) convertFX(w http.ResponseWriter, r *http.Request) {
	var req struct {
		QuoteID      string `json:"quote_id"`
		FromWalletID string `json:"from_wallet_id"`
		ToWalletID   string `json:"to_wallet_id"`
		Amount       int64  `json:"amount"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, s.logger, err)
		return
	}
	ctx := r.Context()
	if ik := r.Header.Get("Idempotency-Key"); ik != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, grpcx.IdempotencyMeta, ik)
	}
	resp, err := s.wallet.ConvertFX(ctx, &walletv1.ConvertFXRequest{
		QuoteId:      req.QuoteID,
		FromWalletId: req.FromWalletID,
		ToWalletId:   req.ToWalletID,
		Amount:       req.Amount,
	})
	if err != nil {
		httpx.Error(w, r, s.logger, grpcx.FromError(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"transaction_id": resp.GetTransactionId(),
		"quote_id":       resp.GetQuoteId(),
		"from_wallet_id": resp.GetFromWalletId(),
		"to_wallet_id":   resp.GetToWalletId(),
		"source_amount":  resp.GetSourceAmount(),
		"fee_amount":     resp.GetFeeAmount(),
		"target_amount":  resp.GetTargetAmount(),
		"from_currency":  resp.GetFromCurrency(),
		"to_currency":    resp.GetToCurrency(),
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
