package schedule

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// storeContract holds the rules for each Store. It always runs on the memory store. The integration
// test runs it on PostgreSQL. PostgreSQL uses its own clock, thus the waits are real.
func storeContract(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	acquire := func(t *testing.T, name, holder string, ttl, gap time.Duration) bool {
		t.Helper()
		ok, err := s.Acquire(ctx, name, holder, ttl, gap)
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		return ok
	}
	release := func(t *testing.T, name, holder string) {
		t.Helper()
		if err := s.Release(ctx, name, holder); err != nil {
			t.Fatalf("release: %v", err)
		}
	}

	t.Run("one of two concurrent acquirers wins", func(t *testing.T) {
		for i := 0; i < 10; i++ {
			release(t, "race", "a")
			release(t, "race", "b")
			time.Sleep(2 * time.Millisecond)
			var wins atomic.Int32
			var wg sync.WaitGroup
			for _, holder := range []string{"a", "b"} {
				holder := holder
				wg.Add(1)
				go func() {
					defer wg.Done()
					ok, err := s.Acquire(ctx, "race", holder, time.Minute, 0)
					if err != nil {
						t.Errorf("acquire: %v", err)
					}
					if ok {
						wins.Add(1)
					}
				}()
			}
			wg.Wait()
			if wins.Load() != 1 {
				t.Fatalf("winners = %d, want 1", wins.Load())
			}
		}
	})

	t.Run("a released lease waits for the interval", func(t *testing.T) {
		if !acquire(t, "interval", "a", time.Minute, 500*time.Millisecond) {
			t.Fatal("a new schedule must be free")
		}
		release(t, "interval", "a")
		time.Sleep(20 * time.Millisecond)
		if acquire(t, "interval", "b", time.Minute, 500*time.Millisecond) {
			t.Fatal("the interval has not passed")
		}
		time.Sleep(600 * time.Millisecond)
		if !acquire(t, "interval", "b", time.Minute, 500*time.Millisecond) {
			t.Fatal("the interval has passed")
		}
	})

	t.Run("a zero interval takes a free lease at once", func(t *testing.T) {
		acquire(t, "manual", "a", time.Minute, 0)
		release(t, "manual", "a")
		time.Sleep(2 * time.Millisecond)
		if !acquire(t, "manual", "b", time.Minute, 0) {
			t.Fatal("a released lease must be free")
		}
	})

	t.Run("the lease of a crashed holder ends", func(t *testing.T) {
		acquire(t, "crash", "a", 300*time.Millisecond, 0)
		if acquire(t, "crash", "b", time.Minute, 0) {
			t.Fatal("the lease is held")
		}
		time.Sleep(400 * time.Millisecond)
		if !acquire(t, "crash", "b", time.Minute, 0) {
			t.Fatal("the lease has ended")
		}
	})

	t.Run("only the holder can release", func(t *testing.T) {
		acquire(t, "owner", "a", time.Minute, 0)
		release(t, "owner", "b")
		if acquire(t, "owner", "b", time.Minute, 0) {
			t.Fatal("another holder released the lease")
		}
	})

	t.Run("schedules do not share a lease", func(t *testing.T) {
		acquire(t, "one", "a", time.Minute, time.Hour)
		if !acquire(t, "two", "a", time.Minute, time.Hour) {
			t.Fatal("a second name must be free")
		}
	})
}
