package schedule

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMemoryStoreContract(t *testing.T) { storeContract(t, NewMemoryStore()) }

type brokenStore struct{ err error }

func (b brokenStore) Acquire(context.Context, string, string, time.Duration, time.Duration) (bool, error) {
	return false, b.err
}
func (b brokenStore) Release(context.Context, string, string) error { return b.err }

func TestTake(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := NewMemoryStore()
	release, ok, err := Take(ctx, s, Retention, time.Minute, 0)
	if err != nil || !ok {
		t.Fatalf("take = %v %v", ok, err)
	}
	if _, again, err := Take(ctx, s, Retention, time.Minute, 0); again || err != nil {
		t.Fatalf("second take = %v %v", again, err)
	}
	cancel()
	if err := release(); err != nil {
		t.Fatalf("release after cancel: %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, again, _ := Take(context.Background(), s, Retention, time.Minute, 0); !again {
		t.Fatal("a released lease must be free")
	}

	down := errors.New("down")
	if _, ok, err := Take(context.Background(), brokenStore{down}, Retention, time.Minute, 0); ok || !errors.Is(err, down) {
		t.Fatalf("broken store: %v %v", ok, err)
	}
}

func TestPollEvery(t *testing.T) {
	for _, tc := range []struct{ interval, want time.Duration }{
		{time.Second, 100 * time.Millisecond},
		{time.Hour, time.Minute},
		{24 * time.Hour, time.Minute},
		{5 * time.Nanosecond, 5 * time.Nanosecond},
	} {
		if got := PollEvery(tc.interval); got != tc.want {
			t.Errorf("PollEvery(%v) = %v, want %v", tc.interval, got, tc.want)
		}
	}
}
