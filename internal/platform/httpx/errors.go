package httpx

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

// Stable machine-readable API error codes.
const (
	CodeValidation       = "VALIDATION_ERROR"
	CodeBadRequest       = "BAD_REQUEST"
	CodeNotFound         = "NOT_FOUND"
	CodeMethodNotAllowed = "METHOD_NOT_ALLOWED"
	CodePayloadTooLarge  = "PAYLOAD_TOO_LARGE"
	CodeUnsupportedMedia = "UNSUPPORTED_MEDIA_TYPE"
	CodeRateLimited      = "RATE_LIMITED"
	CodeOriginNotAllowed = "ORIGIN_NOT_ALLOWED"
	CodeServiceUnavail   = "SERVICE_UNAVAILABLE"
	CodeInternal         = "INTERNAL_ERROR"
)

// AppError is a safe, client-facing error. Message is always safe to show to a
// client; cause is retained for server-side logs only.
type AppError struct {
	Status  int
	Code    string
	Message string
	Details any
	cause   error
}

// Error implements error. It includes the cause for logs but never for clients.
func (e *AppError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.cause != nil {
		return e.Code + ": " + e.Message + ": " + e.cause.Error()
	}
	return e.Code + ": " + e.Message
}

// Unwrap exposes the internal cause to errors.Is and errors.As.
func (e *AppError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// WithDetails returns a copy carrying safe structured details.
func (e *AppError) WithDetails(details any) *AppError {
	clone := *e
	clone.Details = details
	return &clone
}

// WithCause returns a copy carrying an internal cause.
func (e *AppError) WithCause(cause error) *AppError {
	clone := *e
	clone.cause = cause
	return &clone
}

// NewError builds a safe application error.
func NewError(status int, code, message string) *AppError {
	return &AppError{Status: status, Code: code, Message: message}
}

// Validation builds a 400 validation error with structured field details.
func Validation(details any) *AppError {
	return NewError(http.StatusBadRequest, CodeValidation, "Request validation failed.").WithDetails(details)
}

// BadRequest builds a 400 error.
func BadRequest(message string) *AppError {
	return NewError(http.StatusBadRequest, CodeBadRequest, message)
}

// NotFound builds a 404 error.
func NotFound() *AppError {
	return NewError(http.StatusNotFound, CodeNotFound, "The requested resource was not found.")
}

// MethodNotAllowed builds a 405 error.
func MethodNotAllowed() *AppError {
	return NewError(http.StatusMethodNotAllowed, CodeMethodNotAllowed, "The HTTP method is not allowed for this resource.")
}

// PayloadTooLarge builds a 413 error.
func PayloadTooLarge() *AppError {
	return NewError(http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "The request body is too large.")
}

// UnsupportedMedia builds a 415 error.
func UnsupportedMedia() *AppError {
	return NewError(http.StatusUnsupportedMediaType, CodeUnsupportedMedia, "Content-Type must be application/json.")
}

// TooManyRequests builds a 429 error with a whole-second retry hint.
func TooManyRequests(retryAfterSeconds int) *AppError {
	if retryAfterSeconds < 1 {
		retryAfterSeconds = 1
	}
	return NewError(http.StatusTooManyRequests, CodeRateLimited, "Too many requests. Please retry later.").
		WithDetails(struct {
			RetryAfterSeconds int `json:"retryAfterSeconds"`
		}{RetryAfterSeconds: retryAfterSeconds})
}

// ServiceUnavailable builds a 503 error without leaking dependency details.
func ServiceUnavailable(message string) *AppError {
	return NewError(http.StatusServiceUnavailable, CodeServiceUnavail, message)
}

// Internal builds a 500 error with no internal detail exposed.
func Internal(cause error) *AppError {
	return NewError(http.StatusInternalServerError, CodeInternal, "An unexpected error occurred.").WithCause(cause)
}

// WriteError writes err using the standard error envelope. Unknown errors
// become a generic 500 so database and infrastructure details never leak.
func WriteError(c *gin.Context, err error) {
	if c == nil {
		return
	}
	if c.Writer.Written() {
		c.Abort()
		return
	}

	var appErr *AppError
	if !errors.As(err, &appErr) || appErr == nil || appErr.Status < 400 || appErr.Status > 599 || appErr.Code == "" {
		appErr = Internal(err)
	}

	if appErr.Status >= http.StatusInternalServerError && appErr.cause != nil {
		log := LoggerFromContext(c)
		log.Error().
			Err(appErr.cause).
			Str("request_id", RequestIDFromContext(c)).
			Str("code", appErr.Code).
			Msg("request failed with server error")
	}

	c.AbortWithStatusJSON(appErr.Status, ErrorEnvelope{
		Error: ErrorBody{Code: appErr.Code, Message: appErr.Message, Details: appErr.Details},
		Meta:  NewMeta(c),
	})
}
