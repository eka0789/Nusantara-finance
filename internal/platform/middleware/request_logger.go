package middleware

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

// RequestLogger adds a request-scoped logger and writes one structured access
// log per request. It logs method, path, status, and duration, never headers,
// bodies, query strings, or tokens.
func RequestLogger(base zerolog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		log := base.With().
			Str("request_id", httpx.RequestIDFromContext(c)).
			Logger()
		httpx.SetLogger(c, log)

		c.Next()

		status := c.Writer.Status()
		duration := time.Since(start)
		var event *zerolog.Event
		switch {
		case status >= 500:
			event = log.Error()
		case status >= 400:
			event = log.Warn()
		default:
			event = log.Info()
		}
		event.
			Str("method", c.Request.Method).
			Str("path", c.Request.URL.Path).
			Int("status", status).
			Int64("duration_ms", duration.Milliseconds()).
			Int("response_bytes", max(c.Writer.Size(), 0)).
			Msg("http_request")
	}
}
