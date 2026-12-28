// Package ratelimit limits how often one caller may use one group of inbound routes.
package ratelimit

import (
	"context"
	"time"
)

// Result is the answer of a Limiter for one request.
type Result struct {
	// Allowed reports whether the request may continue.
	Allowed bool
	// RetryAfter is the time until the next request is allowed, rounded up to whole seconds.
	// It is zero when Allowed is true.
	RetryAfter time.Duration
	// Report is true for the first refusal of a key in one minute, so a flood writes one log line.
	Report bool
}

// Limiter decides whether a key may make one more request now.
type Limiter interface {
	// Allow takes one token of key. A refused request takes no token.
	Allow(ctx context.Context, key string) (Result, error)
}
