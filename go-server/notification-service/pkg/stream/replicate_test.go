package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// run starts the broker and stops it, with a bounded wait, when the test ends.
func run(t *testing.T, b *Broker) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); b.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not stop")
		}
	})
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func take(t *testing.T, s *Subscription) Message {
	t.Helper()
	select {
	case m := <-s.C:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
		return Message{}
	}
}

func (b *MemoryBus) feedCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.feeds)
}

func TestCuesReachTheClientsOfEveryReplicaOnce(t *testing.T) {
	bus := NewMemoryBus()
	a := NewBroker(2).WithBus(bus, quiet())
	b := NewBroker(2).WithBus(bus, quiet())
	onA, _ := a.Subscribe()
	onB, _ := b.Subscribe()
	run(t, a)
	run(t, b)
	waitFor(t, "both subscriptions", func() bool { return bus.feedCount() == 2 })

	a.Publish(Message{Type: TypeEvent, ID: "e1", AttentionClass: "critical"})
	b.Publish(Message{Type: TypeInbox})
	for name, s := range map[string]*Subscription{"a": onA, "b": onB} {
		got := map[Message]int{take(t, s): 1}
		got[take(t, s)]++
		want := Message{Type: TypeEvent, ID: "e1", AttentionClass: "critical"}
		if got[want] != 1 || got[Message{Type: TypeInbox}] != 1 {
			t.Fatalf("%s got %v", name, got)
		}
		select {
		case m := <-s.C:
			t.Fatalf("%s heard %+v twice", name, m)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func TestOnlyCueTypesFromOtherReplicasAreDelivered(t *testing.T) {
	bus := NewMemoryBus()
	b := NewBroker(1).WithBus(bus, quiet())
	s, _ := b.Subscribe()
	run(t, b)
	waitFor(t, "the subscription", func() bool { return bus.feedCount() == 1 })
	for _, m := range []Message{{Type: TypeReady}, {Type: "other"}, {Type: TypeInbox}} {
		if err := bus.Publish(context.Background(), Envelope{Origin: "x", Message: m}); err != nil {
			t.Fatal(err)
		}
	}
	if got := take(t, s); got.Type != TypeInbox {
		t.Fatalf("got %+v", got)
	}
}

// Messages between replicas are cues only: no field may carry notification content.
func TestEnvelopeHoldsOnlyCueFields(t *testing.T) {
	data, err := json.Marshal(Envelope{Origin: "o", Message: Message{Type: TypeEvent, ID: "e", AttentionClass: "standard"}})
	want := `{"origin":"o","message":{"type":"event","id":"e","attentionClass":"standard"}}`
	if err != nil || string(data) != want {
		t.Fatalf("envelope = %s, %v", data, err)
	}
}

func TestAFullOutboxDropsTheOldestCue(t *testing.T) {
	b := NewBroker(1).WithBus(NewMemoryBus(), quiet())
	for i := 0; i < outboxSize+2; i++ { // Run is not started: nothing drains the outbox
		b.Publish(Message{Type: TypeEvent, ID: fmt.Sprint(i)})
	}
	if n := len(b.remote.outbox); n != outboxSize {
		t.Fatalf("waiting = %d", n)
	}
	if first := <-b.remote.outbox; first.ID != "2" {
		t.Fatalf("oldest kept = %s", first.ID)
	}
}

// flakyBus refuses the first subscriptions and publishes, and can end a feed.
type flakyBus struct {
	*MemoryBus
	refuse    int32
	tries     atomic.Int32
	published atomic.Int32
	feeds     chan Feed
}

func (f *flakyBus) Publish(ctx context.Context, e Envelope) error {
	if f.published.Add(1) == 1 {
		return errors.New("down")
	}
	return f.MemoryBus.Publish(ctx, e)
}

func (f *flakyBus) Subscribe(ctx context.Context) (Feed, error) {
	if f.tries.Add(1) <= f.refuse {
		return nil, errors.New("down")
	}
	feed, err := f.MemoryBus.Subscribe(ctx)
	f.feeds <- feed
	return feed, err
}

func TestBrokerSubscribesAgainAfterAFailureOrALostFeed(t *testing.T) {
	bus := &flakyBus{MemoryBus: NewMemoryBus(), refuse: 2, feeds: make(chan Feed, 4)}
	b := NewBroker(1).WithBus(bus, quiet())
	b.remote.retryMin, b.remote.retryMax = time.Millisecond, 2*time.Millisecond
	s, _ := b.Subscribe()
	run(t, b)

	first := <-bus.feeds
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	<-bus.feeds
	// The failed publish loses that cue for other replicas only; local clients have it.
	b.Publish(Message{Type: TypeEvent, ID: "local"})
	b.Publish(Message{Type: TypeEvent, ID: "next"})
	if a, c := take(t, s), take(t, s); a.ID != "local" || c.ID != "next" {
		t.Fatalf("got %s, %s", a.ID, c.ID)
	}
	waitFor(t, "both publishes", func() bool { return bus.published.Load() == 2 })
	if err := bus.MemoryBus.Publish(context.Background(), Envelope{Origin: "x", Message: Message{Type: TypeInbox}}); err != nil {
		t.Fatal(err)
	}
	if got := take(t, s); got.Type != TypeInbox {
		t.Fatalf("after resubscribe got %+v", got)
	}
}

func TestRunWithoutABusReturns(t *testing.T) {
	NewBroker(1).Run(context.Background())
}
