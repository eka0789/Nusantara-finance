package middleware

import (
	"math"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/ratelimit"
)

// RateLimit applies a shared limiter keyed by client IP. In Phase 1 there is
// no authenticated subject yet; a later phase can key by user or merchant.
func RateLimit(limiter ratelimit.Limiter, cfg config.RateLimitConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !cfg.Enabled {
			c.Next()
			return
		}
		if limiter == nil {
			handleLimiterFailure(c, cfg.FailClosed, "rate limiter is not configured")
			return
		}

		decision, err := limiter.Allow(c.Request.Context(), "ip:"+c.ClientIP())
		if err != nil {
			handleLimiterFailure(c, cfg.FailClosed, "rate limiter unavailable")
			return
		}

		c.Header("X-RateLimit-Limit", strconv.Itoa(decision.Limit))
		c.Header("X-RateLimit-Remaining", strconv.Itoa(decision.Remaining))
		resetAt := time.Now().UTC().Add(decision.ResetAfter).Unix()
		c.Header("X-RateLimit-Reset", strconv.FormatInt(resetAt, 10))

		if !decision.Allowed {
			retryAfter := int(math.Ceil(decision.ResetAfter.Seconds()))
			if retryAfter < 1 {
				retryAfter = 1
			}
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			httpx.WriteError(c, httpx.TooManyRequests(retryAfter))
			return
		}
		c.Next()
	}
}

func handleLimiterFailure(c *gin.Context, failClosed bool, reason string) {
	requestLog := httpx.LoggerFromContext(c)
	log := requestLog.Warn().
		Str("request_id", httpx.RequestIDFromContext(c)).
		Str("reason", reason)
	if failClosed {
		log.Msg("rate limiter failed closed")
		httpx.WriteError(c, httpx.ServiceUnavailable("The service is temporarily unavailable. Please retry shortly."))
		return
	}
	log.Msg("rate limiter failed open")
	c.Next()
}
