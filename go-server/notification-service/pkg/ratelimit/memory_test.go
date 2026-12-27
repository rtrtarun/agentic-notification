package ratelimit

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newClock() *clock { return &clock{t: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)} }

func allow(t *testing.T, l Limiter, key string) Result {
	t.Helper()
	res, err := l.Allow(context.Background(), key)
	if err != nil {
		t.Fatalf("Allow: %v", err)
	}
	return res
}

func TestABucketHoldsOneMinuteThenRefills(t *testing.T) {
	c := newClock()
	l := NewMemoryLimiter(3, c.now)
	for i := 0; i < 3; i++ {
		if !allow(t, l, "a").Allowed {
			t.Fatalf("request %d of the burst was refused", i+1)
		}
	}
	if res := allow(t, l, "a"); res.Allowed || res.RetryAfter != 20*time.Second {
		t.Fatalf("after the burst: %+v, want refused for 20s", res)
	}
	c.advance(20 * time.Second)
	if !allow(t, l, "a").Allowed {
		t.Fatal("one token must be back after 20s")
	}
	if allow(t, l, "a").Allowed {
		t.Fatal("only one token is back after 20s")
	}
	c.advance(time.Hour)
	for i := 0; i < 3; i++ {
		if !allow(t, l, "a").Allowed {
			t.Fatalf("request %d after a long pause was refused", i+1)
		}
	}
	if allow(t, l, "a").Allowed {
		t.Fatal("a long pause must not store more than one minute of requests")
	}
}

func TestRetryAfterIsRoundedUpToWholeSeconds(t *testing.T) {
	tests := []struct {
		name      string
		perMinute int
		wait      time.Duration
		want      time.Duration
	}{
		{"part of a second left", 600, 0, time.Second},
		{"whole seconds left", 2, 0, 30 * time.Second},
		{"part of the wait has passed", 2, 500 * time.Millisecond, 30 * time.Second},
		{"one nanosecond left", 2, 30*time.Second - 1, time.Second},
		{"a step that is not a whole number of seconds", 7, 0, 9 * time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newClock()
			l := NewMemoryLimiter(tc.perMinute, c.now)
			for i := 0; i < tc.perMinute; i++ {
				allow(t, l, "a")
			}
			c.advance(tc.wait)
			if res := allow(t, l, "a"); res.Allowed || res.RetryAfter != tc.want {
				t.Fatalf("got %+v, want refused with RetryAfter %s", res, tc.want)
			}
		})
	}
}

func TestARefusedRequestTakesNoToken(t *testing.T) {
	c := newClock()
	l := NewMemoryLimiter(1, c.now)
	allow(t, l, "a")
	for i := 0; i < 100; i++ {
		allow(t, l, "a")
	}
	c.advance(time.Minute)
	if !allow(t, l, "a").Allowed {
		t.Fatal("refused requests must not push the next token away")
	}
}

func TestKeysDoNotShareABucket(t *testing.T) {
	l := NewMemoryLimiter(1, newClock().now)
	if !allow(t, l, "a").Allowed || allow(t, l, "a").Allowed || !allow(t, l, "b").Allowed {
		t.Fatal("each key has its own bucket")
	}
}

func TestOneRefusalAMinuteIsReported(t *testing.T) {
	c := newClock()
	l := NewMemoryLimiter(1, c.now)
	allow(t, l, "a")
	if !allow(t, l, "a").Report {
		t.Fatal("the first refusal is reported")
	}
	c.advance(30 * time.Second)
	if allow(t, l, "a").Report {
		t.Fatal("a second refusal in the same minute is not reported")
	}
	c.advance(30 * time.Second)
	allow(t, l, "a") // the token that came back
	if !allow(t, l, "a").Report {
		t.Fatal("a refusal a minute later is reported")
	}
}

func TestTheNumberOfBucketsIsBounded(t *testing.T) {
	c := newClock()
	l := NewMemoryLimiter(1, c.now)
	l.max = 3
	allow(t, l, "old-1")
	allow(t, l, "old-2")
	c.advance(time.Minute) // both are full again
	allow(t, l, "busy")
	allow(t, l, "new")
	if len(l.buckets) != 2 {
		t.Fatalf("full buckets go first: %d buckets, want busy and new", len(l.buckets))
	}
	if allow(t, l, "busy").Allowed {
		t.Fatal("an empty bucket must survive the eviction of full ones")
	}
	for i := 0; i < 20; i++ {
		allow(t, l, strconv.Itoa(i))
		if len(l.buckets) > l.max {
			t.Fatalf("%d buckets, more than the cap %d", len(l.buckets), l.max)
		}
	}
}

func TestConcurrentRequestsNeverPassTheLimit(t *testing.T) {
	l := NewMemoryLimiter(50, newClock().now)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if res, err := l.Allow(context.Background(), "a"); err == nil && res.Allowed {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 50 {
		t.Fatalf("allowed %d requests, want 50", allowed.Load())
	}
}
