package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	redisx "github.com/vrundupadhyay/payments/internal/platform/redis"
)

type ctxKey string

const (
	txCtxKey       ctxKey = "idempotency_pgx_tx"
	retryErrCtxKey ctxKey = "idempotency_retry_err"
)

type retryHolder struct {
	mu  sync.Mutex
	err error
}

// WithTx attaches a shared pgx.Tx onto ctx so downstream stores commit atomically with idempotency completion.
func WithTx(ctx context.Context, tx pgx.Tx) context.Context {
	return context.WithValue(ctx, txCtxKey, tx)
}

// TxFromContext returns an active transaction attached by idempotency middleware, if any.
func TxFromContext(ctx context.Context) (pgx.Tx, bool) {
	tx, ok := ctx.Value(txCtxKey).(pgx.Tx)
	return tx, ok && tx != nil
}

// RecordRetryable stores a transient SQLSTATE error on ctx so Middleware retries the transaction cleanly.
func RecordRetryable(ctx context.Context, err error) {
	if err == nil || !postgres.IsRetryable(err) {
		return
	}
	if h, ok := ctx.Value(retryErrCtxKey).(*retryHolder); ok && h != nil {
		h.mu.Lock()
		h.err = err
		h.mu.Unlock()
	}
}

func withRetryHolder(ctx context.Context) (context.Context, *retryHolder) {
	h := &retryHolder{}
	return context.WithValue(ctx, retryErrCtxKey, h), h
}

// Store implements Postgres-backed idempotency + optional Redis 1h fast-path cache.
type Store struct {
	pool   *pgxpool.Pool
	cache  *redisx.Cache
	logger *slog.Logger
}

func NewStore(pool *pgxpool.Pool, cache *redisx.Cache, logger *slog.Logger) *Store {
	return &Store{pool: pool, cache: cache, logger: logger}
}

// Fingerprint computes SHA-256 over method + path + canonicalized JSON body.
func Fingerprint(method, path string, body []byte) string {
	canon := canonicalJSON(body)
	sum := sha256.Sum256([]byte(method + "\n" + path + "\n" + string(canon)))
	return hex.EncodeToString(sum[:])
}

func canonicalJSON(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return trimmed
	}
	out, err := json.Marshal(v)
	if err != nil {
		return trimmed
	}
	return out
}

type AcquireResult struct {
	Replay       bool
	StatusCode   int
	ResponseBody []byte
}

// Acquire claims an idempotency key or returns a completed replay / 409 / 422 error.
func (s *Store) Acquire(ctx context.Context, scope, key, fingerprint string) (AcquireResult, error) {
	// Purge expired matching key first
	_, _ = s.pool.Exec(ctx, `
		DELETE FROM idempotency_keys
		WHERE scope = $1 AND key = $2 AND expires_at < now()`,
		scope, key)

	var claimed string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO idempotency_keys (scope, key, fingerprint, status, locked_at, expires_at)
		VALUES ($1, $2, $3, 'in_progress', now(), now() + interval '24 hours')
		ON CONFLICT (scope, key) DO UPDATE
		SET fingerprint = EXCLUDED.fingerprint,
		    status = 'in_progress',
		    locked_at = now(),
		    completed_at = NULL,
		    response_code = NULL,
		    response_body = NULL,
		    expires_at = EXCLUDED.expires_at
		WHERE idempotency_keys.expires_at < now()
		   OR (idempotency_keys.status = 'in_progress' AND idempotency_keys.locked_at < now() - interval '1 minute')
		RETURNING status`,
		scope, key, fingerprint).Scan(&claimed)
	if err == nil {
		return AcquireResult{}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return AcquireResult{}, apperr.Internal(err)
	}

	// Row exists and was neither expired nor a stale >1m in_progress lease.
	var storedFP, status string
	var code *int
	var body []byte
	err = s.pool.QueryRow(ctx, `
		SELECT fingerprint, status, response_code, response_body
		FROM idempotency_keys
		WHERE scope = $1 AND key = $2`,
		scope, key).Scan(&storedFP, &status, &code, &body)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Concurrent cleaner removed expired row between statements; retry claim once.
			return s.Acquire(ctx, scope, key, fingerprint)
		}
		return AcquireResult{}, apperr.Internal(err)
	}

	if storedFP != fingerprint {
		return AcquireResult{}, apperr.Rule("idempotency_key_reused", "idempotency key already used with different request payload")
	}
	if status == "in_progress" {
		return AcquireResult{}, apperr.Conflict("request_in_progress", "identical request is already in progress")
	}
	stCode := http.StatusOK
	if code != nil {
		stCode = *code
	}
	if s.cache != nil {
		s.cache.Set(ctx, scope, key, redisx.CachedResponse{
			Fingerprint: storedFP,
			StatusCode:  stCode,
			Body:        body,
		})
	}
	return AcquireResult{Replay: true, StatusCode: stCode, ResponseBody: body}, nil
}

// CompleteTx marks key completed inside the caller's Postgres transaction.
func (s *Store) CompleteTx(ctx context.Context, tx pgx.Tx, scope, key string, code int, body []byte) error {
	_, err := tx.Exec(ctx, `
		UPDATE idempotency_keys
		SET status = 'completed',
		    response_code = $3,
		    response_body = $4,
		    completed_at = now()
		WHERE scope = $1 AND key = $2`,
		scope, key, code, body)
	return err
}

// ReleaseInProgress deletes an in_progress row after a 4xx business/validation error so caller can fix and retry.
func (s *Store) ReleaseInProgress(ctx context.Context, scope, key string) {
	_, _ = s.pool.Exec(ctx, `
		DELETE FROM idempotency_keys
		WHERE scope = $1 AND key = $2 AND status = 'in_progress'`,
		scope, key)
}

// SweepExpired deletes expired idempotency rows.
func (s *Store) SweepExpired(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM idempotency_keys WHERE expires_at < now()`)
	return tag.RowsAffected(), err
}

type captureWriter struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func newCaptureWriter() *captureWriter {
	return &captureWriter{header: make(http.Header), status: http.StatusOK}
}

func (c *captureWriter) Header() http.Header         { return c.header }
func (c *captureWriter) WriteHeader(code int)        { c.status = code }
func (c *captureWriter) Write(p []byte) (int, error) { return c.buf.Write(p) }

func writeBuffered(w http.ResponseWriter, cap *captureWriter) {
	for k, vals := range cap.header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(cap.status)
	_, _ = w.Write(cap.buf.Bytes())
}

// Middleware enforces atomic Postgres + fail-open Redis idempotency for mutating handlers.
func (s *Store) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if key == "" {
			httpx.Error(w, r, s.logger, apperr.BadRequest("missing_idempotency_key", "Idempotency-Key header is required"))
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				httpx.Error(w, r, s.logger, apperr.PayloadTooLarge("request body exceeds 1MB limit"))
				return
			}
			httpx.Error(w, r, s.logger, apperr.BadRequest("invalid_body", "failed to read request body"))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(rawBody))

		scope := r.Method + ":" + r.URL.Path
		fp := Fingerprint(r.Method, r.URL.Path, rawBody)

		// 1. Redis fast-path (fail-open)
		if s.cache != nil {
			if cached := s.cache.Get(r.Context(), scope, key); cached != nil {
				if cached.Fingerprint != fp {
					httpx.Error(w, r, s.logger, apperr.Rule("idempotency_key_reused", "idempotency key already used with different request payload"))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Idempotency-Replayed", "true")
				w.WriteHeader(cached.StatusCode)
				_, _ = w.Write(cached.Body)
				return
			}
		}

		// 2. Postgres acquire
		acq, err := s.Acquire(r.Context(), scope, key, fp)
		if err != nil {
			httpx.Error(w, r, s.logger, err)
			return
		}
		if acq.Replay {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Idempotency-Replayed", "true")
			w.WriteHeader(acq.StatusCode)
			_, _ = w.Write(acq.ResponseBody)
			return
		}

		// 3. Execute handler inside ReadCommitted Postgres tx + retry loop on 40001/40P01
		var finalCap *captureWriter
		err = postgres.RetryTx(r.Context(), 5, func() error {
			tx, err := s.pool.BeginTx(r.Context(), pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
			if err != nil {
				return err
			}
			defer func() {
				_ = tx.Rollback(r.Context())
			}()

			r.Body = io.NopCloser(bytes.NewReader(rawBody))
			ctxWithTx, holder := withRetryHolder(WithTx(r.Context(), tx))
			capW := newCaptureWriter()

			next.ServeHTTP(capW, r.WithContext(ctxWithTx))

			holder.mu.Lock()
			retryErr := holder.err
			holder.mu.Unlock()
			if retryErr != nil {
				return retryErr
			}

			if capW.status >= 200 && capW.status < 300 {
				if err := s.CompleteTx(r.Context(), tx, scope, key, capW.status, capW.buf.Bytes()); err != nil {
					return err
				}
				if err := tx.Commit(r.Context()); err != nil {
					return err
				}
			}
			finalCap = capW
			return nil
		})
		if err != nil {
			httpx.Error(w, r, s.logger, apperr.Internal(err))
			return
		}

		if finalCap.status >= 200 && finalCap.status < 300 {
			if s.cache != nil {
				s.cache.Set(r.Context(), scope, key, redisx.CachedResponse{
					Fingerprint: fp,
					StatusCode:  finalCap.status,
					Body:        finalCap.buf.Bytes(),
				})
			}
		} else if finalCap.status >= 400 && finalCap.status < 500 {
			s.ReleaseInProgress(r.Context(), scope, key)
		}

		writeBuffered(w, finalCap)
	})
}

// ExecuteJSON runs fn inside an atomic ReadCommitted Postgres transaction sharing idempotency completion and Redis caching.
func (s *Store) ExecuteJSON(ctx context.Context, scope, key, fp string, fn func(context.Context) ([]byte, error)) ([]byte, bool, error) {
	if s == nil {
		b, err := fn(ctx)
		return b, false, err
	}
	if key == "" {
		return nil, false, apperr.BadRequest("missing_idempotency_key", "Idempotency-Key header is required")
	}

	if s.cache != nil {
		if cached := s.cache.Get(ctx, scope, key); cached != nil {
			if cached.Fingerprint != fp {
				return nil, false, apperr.Rule("idempotency_key_reused", "idempotency key already used with different request payload")
			}
			return cached.Body, true, nil
		}
	}

	acq, err := s.Acquire(ctx, scope, key, fp)
	if err != nil {
		return nil, false, err
	}
	if acq.Replay {
		return acq.ResponseBody, true, nil
	}

	var respBytes []byte
	err = postgres.RetryTx(ctx, 5, func() error {
		tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()

		ctxTx, holder := withRetryHolder(WithTx(ctx, tx))
		b, fnErr := fn(ctxTx)
		holder.mu.Lock()
		rErr := holder.err
		holder.mu.Unlock()
		if rErr != nil {
			return rErr
		}
		if fnErr != nil {
			return fnErr
		}

		if err := s.CompleteTx(ctx, tx, scope, key, http.StatusOK, b); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		respBytes = b
		return nil
	})
	if err != nil {
		if ae, ok := apperr.As(err); ok && ae.Status >= 400 && ae.Status < 500 {
			s.ReleaseInProgress(ctx, scope, key)
		}
		return nil, false, err
	}

	if s.cache != nil {
		s.cache.Set(ctx, scope, key, redisx.CachedResponse{
			Fingerprint: fp,
			StatusCode:  http.StatusOK,
			Body:        respBytes,
		})
	}
	return respBytes, false, nil
}
