// Package middleware contains the HTTP middleware chain shared by every route.
package middleware

import (
	"regexp"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/httpx"
)

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

// RequestID preserves a well-formed caller correlation ID or generates a new
// UUID. The chosen ID is stored on the request and returned in X-Request-ID.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader("X-Request-ID")
		if !requestIDPattern.MatchString(id) {
			id = uuid.NewString()
		}
		httpx.SetRequestID(c, id)
		c.Header("X-Request-ID", id)
		c.Next()
	}
}
