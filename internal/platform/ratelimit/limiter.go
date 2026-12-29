// Package ratelimit implements a Redis-backed fixed-window rate limiter.
package ratelimit

import (
	"context"
	"time"
)

// Decision is the result of one limiter check.
type Decision struct {
	Allowed    bool
	Limit      int
	Remaining  int
	ResetAfter time.Duration
}

// Limiter checks whether a subject may make another request.
type Limiter interface {
	Allow(ctx context.Context, subject string) (Decision, error)
}
