package middleware

import (
	"fmt"
	"runtime/debug"

	"github.com/gin-gonic/gin"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

// Recovery converts a panic into a generic 500 response. It logs the panic
// type and stack but never the panic value, which could contain sensitive data.
func Recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if recovered := recover(); recovered != nil {
				log := httpx.LoggerFromContext(c)
				log.Error().
					Str("request_id", httpx.RequestIDFromContext(c)).
					Str("panic_type", fmt.Sprintf("%T", recovered)).
					Str("stack", string(debug.Stack())).
					Msg("panic recovered")
				if c.Writer.Written() {
					c.Abort()
					return
				}
				httpx.WriteError(c, httpx.Internal(fmt.Errorf("panic recovered")))
			}
		}()
		c.Next()
	}
}
