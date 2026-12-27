package stream_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/stream"
)

// busContract holds every rule a Bus must keep. newBus returns two handles on one new,
// otherwise unused channel, like two replicas.
func busContract(t *testing.T, newBus func(t *testing.T) (a, b stream.Bus)) {
	t.Helper()
	const wait = 5 * time.Second
	subscribe := func(t *testing.T, b stream.Bus) stream.Feed {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		f, err := b.Subscribe(ctx)
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	publish := func(t *testing.T, b stream.Bus, id string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		e := stream.Envelope{Origin: "o1", Message: stream.Message{Type: stream.TypeEvent, ID: id, AttentionClass: "critical"}}
		if err := b.Publish(ctx, e); err != nil {
			t.Fatalf("publish: %v", err)
		}
	}
	next := func(t *testing.T, f stream.Feed) stream.Envelope {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		e, err := f.Next(ctx)
		if err != nil {
			t.Fatalf("next: %v", err)
		}
		return e
	}

	t.Run("every feed receives every cue whole and in order", func(t *testing.T) {
		a, b := newBus(t)
		own, other := subscribe(t, a), subscribe(t, b)
		publish(t, a, "e1")
		publish(t, a, "e2")
		for _, f := range []stream.Feed{own, other} {
			for _, id := range []string{"e1", "e2"} {
				got := next(t, f)
				want := stream.Envelope{Origin: "o1", Message: stream.Message{Type: stream.TypeEvent, ID: id, AttentionClass: "critical"}}
				if got != want {
					t.Fatalf("got %+v, want %+v", got, want)
				}
			}
		}
	})
	t.Run("publish without a feed succeeds and is not replayed", func(t *testing.T) {
		a, b := newBus(t)
		publish(t, a, "lost")
		f := subscribe(t, b)
		publish(t, a, "seen")
		if got := next(t, f); got.Message.ID != "seen" {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("next ends with the context", func(t *testing.T) {
		a, _ := newBus(t)
		f := subscribe(t, a)
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		started := time.Now()
		if _, err := f.Next(ctx); err == nil {
			t.Fatal("next succeeded after cancel")
		}
		if time.Since(started) > wait {
			t.Fatal("next did not end with its context")
		}
	})
	t.Run("a closed feed fails and close is idempotent", func(t *testing.T) {
		a, _ := newBus(t)
		f := subscribe(t, a)
		if err := f.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("second close: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		if _, err := f.Next(ctx); err == nil {
			t.Fatal("next succeeded on a closed feed")
		}
	})
}

func TestMemoryBusContract(t *testing.T) {
	busContract(t, func(*testing.T) (stream.Bus, stream.Bus) {
		b := stream.NewMemoryBus()
		return b, b
	})
}
