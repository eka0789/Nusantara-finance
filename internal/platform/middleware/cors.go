package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

// CORS allows only exact configured origins. A wildcard is intentionally not
// supported. Preflight requests are answered before rate limiting and routing.
func CORS(allowedOrigins []string) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		allowed[origin] = struct{}{}
	}
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin == "" {
			c.Next()
			return
		}
		c.Writer.Header().Add("Vary", "Origin")

		if _, ok := allowed[origin]; !ok {
			httpx.WriteError(c, httpx.NewError(http.StatusForbidden, httpx.CodeOriginNotAllowed, "This origin is not allowed."))
			return
		}
		c.Header("Access-Control-Allow-Origin", origin)

		if c.Request.Method == http.MethodOptions {
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Request-ID")
			c.Header("Access-Control-Max-Age", "600")
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Header("Access-Control-Expose-Headers", "X-Request-ID")
		c.Next()
	}
}
