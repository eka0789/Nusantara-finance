package ratelimit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
)

// fixedWindowScript atomically increments the window counter and ensures it
// always has an expiry, even if a previous write was interrupted.
var fixedWindowScript = goredis.NewScript(`
local current = redis.call('INCR', KEYS[1])
local ttl = redis.call('PTTL', KEYS[1])
if current == 1 or ttl < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
  ttl = tonumber(ARGV[1])
end
return {current, ttl}
`)

// RedisLimiter stores fixed-window counters in Redis. Multiple API replicas
// therefore share the same limit. Subjects are hashed before becoming keys, so
// client IP addresses are not stored in Redis keys.
type RedisLimiter struct {
	client *goredis.Client
	limit  int
	window time.Duration
	prefix string
}

// NewRedisLimiter creates a limiter using cfg.Requests per cfg.Window.
func NewRedisLimiter(client *goredis.Client, cfg config.RateLimitConfig) *RedisLimiter {
	return &RedisLimiter{
		client: client,
		limit:  cfg.Requests,
		window: cfg.Window,
		prefix: cfg.KeyPrefix,
	}
}

// Allow implements Limiter.
func (l *RedisLimiter) Allow(ctx context.Context, subject string) (Decision, error) {
	if l == nil || l.client == nil {
		return Decision{}, fmt.Errorf("rate limiter is not initialized")
	}
	if subject == "" {
		return Decision{}, fmt.Errorf("rate limit subject is empty")
	}
	if l.limit < 1 || l.window < time.Second {
		return Decision{}, fmt.Errorf("rate limiter is misconfigured")
	}

	sum := sha256.Sum256([]byte(subject))
	key := l.prefix + hex.EncodeToString(sum[:])
	raw, err := fixedWindowScript.Run(ctx, l.client, []string{key}, l.window.Milliseconds()).Slice()
	if err != nil {
		return Decision{}, fmt.Errorf("rate limit script: %w", err)
	}
	if len(raw) != 2 {
		return Decision{}, fmt.Errorf("rate limit script returned %d values", len(raw))
	}
	count, err := toInt64(raw[0])
	if err != nil {
		return Decision{}, fmt.Errorf("rate limit count: %w", err)
	}
	ttlMillis, err := toInt64(raw[1])
	if err != nil {
		return Decision{}, fmt.Errorf("rate limit ttl: %w", err)
	}

	resetAfter := time.Duration(ttlMillis) * time.Millisecond
	if resetAfter <= 0 {
		resetAfter = l.window
	}
	remaining := int64(l.limit) - count
	if remaining < 0 {
		remaining = 0
	}
	return Decision{
		Allowed:    count <= int64(l.limit),
		Limit:      l.limit,
		Remaining:  int(remaining),
		ResetAfter: resetAfter,
	}, nil
}

func toInt64(value any) (int64, error) {
	switch v := value.(type) {
	case int64:
		return v, nil
	case string:
		return strconv.ParseInt(v, 10, 64)
	case []byte:
		return strconv.ParseInt(string(v), 10, 64)
	default:
		return 0, fmt.Errorf("unexpected value type %T", value)
	}
}
