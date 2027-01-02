package main

import (
	"context"
	"sync"
	"time"
)

// runOpen starts fire at a fixed arrival rate for the duration. It is an open model: a slow
// answer never delays the next arrival, so latency cannot hide. Each call runs in its own
// goroutine, and runOpen returns when all calls end. The clock and the sleep are injected.
func runOpen(ctx context.Context, rate float64, d time.Duration, now func() time.Time,
	sleep func(context.Context, time.Duration), fire func(seq int)) int {
	if rate <= 0 || d <= 0 {
		return 0
	}
	interval := time.Duration(float64(time.Second) / rate)
	if interval <= 0 {
		interval = time.Nanosecond
	}
	start := now()
	total := int(float64(d) / float64(interval))
	var wg sync.WaitGroup
	sent := 0
	for i := 0; i < total; i++ {
		due := start.Add(time.Duration(i) * interval)
		if wait := due.Sub(now()); wait > 0 {
			sleep(ctx, wait)
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sent++
		go func(seq int) {
			defer wg.Done()
			fire(seq)
		}(i)
	}
	wg.Wait()
	return sent
}

// sleepCtx waits for d or until the context ends.
func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
