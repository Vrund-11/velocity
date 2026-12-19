package ratelimit

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
)

// Atomic Lua token bucket: refills continuously per elapsed milliseconds.
var tokenBucketScript = redis.NewScript(`
local key = KEYS[1]
local capacity = tonumber(ARGV[1])
local rate_per_ms = tonumber(ARGV[2])
local now_ms = tonumber(ARGV[3])
local ttl_sec = tonumber(ARGV[4])

local data = redis.call("HMGET", key, "tokens", "ts")
local tokens = tonumber(data[1])
local last_ts = tonumber(data[2])

if tokens == nil or last_ts == nil then
  tokens = capacity
  last_ts = now_ms
else
  local elapsed = math.max(0, now_ms - last_ts)
  tokens = math.min(capacity, tokens + elapsed * rate_per_ms)
  last_ts = now_ms
end

local allowed = 0
local retry_ms = 0
if tokens >= 1 then
  tokens = tokens - 1
  allowed = 1
else
  retry_ms = math.ceil((1 - tokens) / rate_per_ms)
end

redis.call("HSET", key, "tokens", string.format("%.6f", tokens), "ts", tostring(last_ts))
redis.call("EXPIRE", key, ttl_sec)
return {allowed, math.floor(tokens), retry_ms}
`)

type Limiter struct {
	client *redis.Client
	logger *slog.Logger
}

func NewLimiter(client *redis.Client, logger *slog.Logger) *Limiter {
	return &Limiter{client: client, logger: logger}
}

type Result struct {
	Allowed    bool
	Remaining  int
	RetryAfter time.Duration
}

// Allow consumes 1 token from key using capacity & per-minute refill rate. Fails open on Redis outage.
func (l *Limiter) Allow(ctx context.Context, key string, capacity int, perMinute int) Result {
	if l == nil || l.client == nil {
		return Result{Allowed: true, Remaining: capacity}
	}
	ratePerMs := float64(perMinute) / 60000.0
	nowMs := time.Now().UnixMilli()
	ttlSec := 120

	res, err := tokenBucketScript.Run(ctx, l.client, []string{"rl:" + key}, capacity, ratePerMs, nowMs, ttlSec).Slice()
	if err != nil {
		if l.logger != nil {
			l.logger.WarnContext(ctx, "redis rate limiter error (failing open)", "key", key, "err", err)
		}
		return Result{Allowed: true, Remaining: capacity}
	}
	allowed := toInt64(res[0]) == 1
	rem := int(toInt64(res[1]))
	retryMs := toInt64(res[2])
	return Result{
		Allowed:    allowed,
		Remaining:  rem,
		RetryAfter: time.Duration(retryMs) * time.Millisecond,
	}
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	default:
		return 0
	}
}

// Middleware enforces token-bucket rate limits using keyFn(r), failing open if Redis is down.
func (l *Limiter) Middleware(capacity, perMinute int, keyFn func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			res := l.Allow(r.Context(), keyFn(r), capacity, perMinute)
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(perMinute))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(res.Remaining))
			if !res.Allowed {
				secs := int(res.RetryAfter.Seconds())
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				httpx.WriteJSON(w, http.StatusTooManyRequests, map[string]any{
					"error": map[string]string{
						"code":    "rate_limited",
						"message": fmt.Sprintf("rate limit exceeded; retry after %ds", secs),
					},
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func ClientIPKey(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if first != "" {
			return "ip:" + first
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return "ip:" + host
	}
	return "ip:" + r.RemoteAddr
}

func CallerOrIPKey(r *http.Request) string {
	if c, ok := authn.CallerFromContext(r.Context()); ok {
		return "user:" + c.UserID.String()
	}
	return ClientIPKey(r)
}
