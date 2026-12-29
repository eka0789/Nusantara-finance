// Package httpx defines the API response envelope, error model, request
// context helpers, and JSON request binding/validation.
package httpx

import (
	"time"

	"github.com/gin-gonic/gin"
)

// Meta is attached to every API response.
type Meta struct {
	RequestID string    `json:"requestId"`
	Timestamp time.Time `json:"timestamp"`
}

// SuccessEnvelope is the standard envelope for successful responses.
type SuccessEnvelope struct {
	Data any  `json:"data"`
	Meta Meta `json:"meta"`
}

// ErrorBody is the stable, client-facing error shape.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// ErrorEnvelope is the standard envelope for failed responses.
type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
	Meta  Meta      `json:"meta"`
}

// NewMeta builds response metadata from the request ID and current UTC time.
func NewMeta(c *gin.Context) Meta {
	return Meta{
		RequestID: RequestIDFromContext(c),
		Timestamp: time.Now().UTC(),
	}
}

// Respond writes a successful response envelope.
func Respond(c *gin.Context, status int, data any) {
	c.JSON(status, SuccessEnvelope{Data: data, Meta: NewMeta(c)})
}
