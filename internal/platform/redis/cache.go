package redisx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// CachedResponse holds completed idempotency response data in Redis.
type CachedResponse struct {
	Fingerprint string `json:"fingerprint"`
	StatusCode  int    `json:"status_code"`
	Body        []byte `json:"body"`
}

// Cache wraps go-redis with fail-open semantics for idempotency fast-path reads/writes.
type Cache struct {
	client *redis.Client
	logger *slog.Logger
	ttl    time.Duration
}

func NewClient(ctx context.Context, addr string) (*redis.Client, error) {
	c := redis.NewClient(&redis.Options{
		Addr:         addr,
		DialTimeout:  2 * time.Second,
		ReadTimeout:  1 * time.Second,
		WriteTimeout: 1 * time.Second,
	})
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := c.Ping(pingCtx).Err(); err != nil {
		return nil, fmt.Errorf("ping redis %s: %w", addr, err)
	}
	return c, nil
}

func NewIdempotencyCache(client *redis.Client, logger *slog.Logger, ttl time.Duration) *Cache {
	if ttl <= 0 {
		ttl = time.Hour
	}
	return &Cache{client: client, logger: logger, ttl: ttl}
}

func cacheKey(scope, key string) string {
	return "idem:" + scope + ":" + key
}

// Get returns nil on cache miss OR Redis outage (fail-open with warning log).
func (c *Cache) Get(ctx context.Context, scope, key string) *CachedResponse {
	if c == nil || c.client == nil {
		return nil
	}
	val, err := c.client.Get(ctx, cacheKey(scope, key)).Bytes()
	if err != nil {
		if !errors.Is(err, redis.Nil) && c.logger != nil {
			c.logger.WarnContext(ctx, "redis idempotency cache get failed (failing open to postgres)", "err", err)
		}
		return nil
	}
	var out CachedResponse
	if err := json.Unmarshal(val, &out); err != nil {
		if c.logger != nil {
			c.logger.WarnContext(ctx, "redis idempotency cache unmarshal failed", "err", err)
		}
		return nil
	}
	return &out
}

// Set caches a completed response best-effort (logs warning on Redis outage).
func (c *Cache) Set(ctx context.Context, scope, key string, resp CachedResponse) {
	if c == nil || c.client == nil {
		return
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return
	}
	if err := c.client.Set(ctx, cacheKey(scope, key), raw, c.ttl).Err(); err != nil && c.logger != nil {
		c.logger.WarnContext(ctx, "redis idempotency cache set failed (ignoring)", "err", err)
	}
}
