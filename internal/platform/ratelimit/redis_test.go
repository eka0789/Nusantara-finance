package ratelimit

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
)

func newTestLimiter(t *testing.T, requests int, window time.Duration) (*RedisLimiter, *miniredis.Miniredis, *goredis.Client) {
	t.Helper()
	server := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	limiter := NewRedisLimiter(client, config.RateLimitConfig{
		Requests:  requests,
		Window:    window,
		KeyPrefix: "test:rl:",
	})
	return limiter, server, client
}

func TestRedisLimiterAllowsUntilLimitThenRejects(t *testing.T) {
	limiter, server, client := newTestLimiter(t, 3, time.Minute)
	ctx := context.Background()

	for i := 1; i <= 3; i++ {
		decision, err := limiter.Allow(ctx, "ip:203.0.113.10")
		if err != nil {
			t.Fatalf("Allow #%d: %v", i, err)
		}
		if !decision.Allowed || decision.Limit != 3 || decision.Remaining != 3-i {
			t.Fatalf("Allow #%d: unexpected decision %+v", i, decision)
		}
		if decision.ResetAfter <= 0 || decision.ResetAfter > time.Minute {
			t.Fatalf("Allow #%d: unexpected reset %s", i, decision.ResetAfter)
		}
	}

	decision, err := limiter.Allow(ctx, "ip:203.0.113.10")
	if err != nil {
		t.Fatalf("Allow #4: %v", err)
	}
	if decision.Allowed || decision.Remaining != 0 {
		t.Fatalf("fourth request should be rejected: %+v", decision)
	}

	// IP addresses are hashed before becoming Redis keys.
	keys := server.Keys()
	if len(keys) != 1 {
		t.Fatalf("expected 1 redis key, got %v", keys)
	}
	if !strings.HasPrefix(keys[0], "test:rl:") || strings.Contains(keys[0], "203.0.113.10") {
		t.Fatalf("unexpected redis key %q", keys[0])
	}
	if ttl := server.TTL(keys[0]); ttl <= 0 || ttl > time.Minute {
		t.Fatalf("unexpected key TTL %s", ttl)
	}
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatalf("client ping: %v", err)
	}
}

func TestRedisLimiterIsolatesSubjectsAndResetsAfterWindow(t *testing.T) {
	limiter, server, _ := newTestLimiter(t, 1, time.Minute)
	ctx := context.Background()

	first, err := limiter.Allow(ctx, "ip:198.51.100.1")
	if err != nil || !first.Allowed {
		t.Fatalf("first subject first call: %+v, %v", first, err)
	}
	second, err := limiter.Allow(ctx, "ip:198.51.100.2")
	if err != nil || !second.Allowed {
		t.Fatalf("second subject should have its own window: %+v, %v", second, err)
	}
	rejected, err := limiter.Allow(ctx, "ip:198.51.100.1")
	if err != nil || rejected.Allowed {
		t.Fatalf("first subject should be limited: %+v, %v", rejected, err)
	}

	server.FastForward(time.Minute + time.Second)

	afterReset, err := limiter.Allow(ctx, "ip:198.51.100.1")
	if err != nil || !afterReset.Allowed {
		t.Fatalf("window did not reset: %+v, %v", afterReset, err)
	}
}

func TestRedisLimiterConcurrentCallsAreAtomic(t *testing.T) {
	const (
		limit = 7
		calls = 60
	)
	limiter, _, _ := newTestLimiter(t, limit, time.Minute)
	ctx := context.Background()

	var allowed atomic.Int64
	var wg sync.WaitGroup
	errs := make(chan error, calls)
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			decision, err := limiter.Allow(ctx, "ip:192.0.2.50")
			if err != nil {
				errs <- err
				return
			}
			if decision.Allowed {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Allow: %v", err)
	}
	if got := allowed.Load(); got != limit {
		t.Fatalf("exactly %d concurrent requests should be allowed, got %d", limit, got)
	}
}

func TestRedisLimiterRejectsInvalidInputs(t *testing.T) {
	limiter, _, _ := newTestLimiter(t, 1, time.Minute)
	ctx := context.Background()

	if _, err := limiter.Allow(ctx, ""); err == nil {
		t.Fatal("empty subject should fail")
	}
	uninitialized := NewRedisLimiter(nil, config.RateLimitConfig{Requests: 1, Window: time.Minute, KeyPrefix: "x:"})
	if _, err := uninitialized.Allow(ctx, "ip:192.0.2.1"); err == nil {
		t.Fatal("nil client should fail")
	}
	badConfig := NewRedisLimiter(limiter.client, config.RateLimitConfig{Requests: 0, Window: time.Second, KeyPrefix: "x:"})
	if _, err := badConfig.Allow(ctx, "ip:192.0.2.1"); err == nil {
		t.Fatal("misconfigured limiter should fail")
	}
}
