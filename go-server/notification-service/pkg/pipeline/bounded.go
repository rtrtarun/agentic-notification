package pipeline

import (
	"context"
	"fmt"
	"time"
)

// boundedCall runs fn and waits for it a maximum of limit. The context that fn receives ends at
// the limit, or when ctx ends. A driver that is stuck in a socket write does not look at its
// context, so the caller stops its wait without fn: it gets the context error and goes on. The
// abandoned fn ends in its own time. Its result is dropped. Go and Java use the same limits for
// the duplicate read and the reservation, so both services stop at the same time (decision A6).
//
// fn must not share mutable state with the caller: give it a copy (see event.Event.Clone).
func boundedCall[T any](ctx context.Context, limit time.Duration, fn func(context.Context) (T, error)) (T, error) {
	cctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1) // buffered: an abandoned call never blocks on it
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{err: fmt.Errorf("bounded call panicked: %v", r)}
			}
		}()
		v, err := fn(cctx)
		done <- result{value: v, err: err}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-cctx.Done():
		select { // an answer that arrived at the same time wins
		case r := <-done:
			return r.value, r.err
		default:
		}
		var zero T
		return zero, fmt.Errorf("no answer in %v: %w", limit, cctx.Err())
	}
}
