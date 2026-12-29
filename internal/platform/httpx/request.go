package httpx

import (
	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"
)

const (
	contextKeyRequestID = "nusantara.request_id"
	contextKeyLogger    = "nusantara.logger"
)

// SetRequestID stores the validated request/correlation ID on the request.
func SetRequestID(c *gin.Context, id string) {
	c.Set(contextKeyRequestID, id)
}

// RequestIDFromContext returns the request/correlation ID, or an empty string.
func RequestIDFromContext(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if v, ok := c.Get(contextKeyRequestID); ok {
		if id, ok := v.(string); ok {
			return id
		}
	}
	return ""
}

// SetLogger stores a request-scoped logger on the request.
func SetLogger(c *gin.Context, log zerolog.Logger) {
	c.Set(contextKeyLogger, log)
}

// LoggerFromContext returns the request-scoped logger, or a disabled logger
// when none was installed.
func LoggerFromContext(c *gin.Context) zerolog.Logger {
	if c != nil {
		if v, ok := c.Get(contextKeyLogger); ok {
			if log, ok := v.(zerolog.Logger); ok {
				return log
			}
		}
	}
	return zerolog.Nop()
}
