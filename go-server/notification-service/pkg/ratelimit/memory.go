package ratelimit

import (
	"context"
	"sync"
	"time"
)

const (
	// maxBuckets bounds memory when there are very many callers.
	maxBuckets = 10_000
	// reportEvery is the shortest time between two reported refusals of one key.
	reportEvery = time.Minute
)

// bucket is one token bucket, kept as the time at which it is full again. That needs only
// whole numbers, so a refill never drifts.
type bucket struct {
	fullAt     time.Time
	reportedAt time.Time
}

// MemoryLimiter is a Limiter of token buckets in this process. A bucket holds one minute of
// requests and refills continuously. With several replicas each keeps its own count, so the
// effective limit is higher.
type MemoryLimiter struct {
	mu      sync.Mutex
	perStep time.Duration // the time that refills one token
	window  time.Duration // the time that refills an empty bucket
	max     int
	buckets map[string]bucket
	now     func() time.Time
}

// NewMemoryLimiter allows perMinute requests per minute for each key. perMinute must be
// more than zero. now is the clock.
func NewMemoryLimiter(perMinute int, now func() time.Time) *MemoryLimiter {
	step := time.Minute / time.Duration(perMinute)
	return &MemoryLimiter{
		perStep: step,
		window:  step * time.Duration(perMinute),
		max:     maxBuckets,
		buckets: map[string]bucket{},
		now:     now,
	}
}

// Allow implements Limiter. It never returns an error.
func (l *MemoryLimiter) Allow(_ context.Context, key string) (Result, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		l.makeRoom(now)
	}
	if b.fullAt.Before(now) {
		b.fullAt = now
	}
	next := b.fullAt.Add(l.perStep)
	if wait := next.Sub(now) - l.window; wait > 0 {
		res := Result{RetryAfter: roundUp(wait, time.Second)}
		if b.reportedAt.IsZero() || now.Sub(b.reportedAt) >= reportEvery {
			b.reportedAt, res.Report = now, true
		}
		l.buckets[key] = b
		return res, nil
	}
	b.fullAt = next
	l.buckets[key] = b
	return Result{Allowed: true}, nil
}

// makeRoom keeps the number of buckets under the cap before a new one is added. A full bucket
// is the same as no bucket, so those go first. If that is not enough, every bucket goes.
// Callers hold the lock.
func (l *MemoryLimiter) makeRoom(now time.Time) {
	if len(l.buckets) < l.max {
		return
	}
	for k, b := range l.buckets {
		if !b.fullAt.After(now) {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) >= l.max {
		l.buckets = map[string]bucket{}
	}
}

// roundUp returns d rounded up to a whole number of unit.
func roundUp(d, unit time.Duration) time.Duration {
	return (d + unit - 1) / unit * unit
}
