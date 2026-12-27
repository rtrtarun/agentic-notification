package pipeline

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/agentpulse/notification-service/pkg/dedup"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// hangBound is well above criticalDedupTimeout and well below go-redis's 3 second read timeout.
const hangBound = 500 * time.Millisecond

// hangingDeduper is a RedisDeduper on a server that accepts connections and never answers, with
// the client options the service uses.
func hangingDeduper(t *testing.T) dedup.Deduper {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	opts, err := dedup.RedisOptions("redis://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(opts)
	t.Cleanup(func() {
		_ = client.Close()
		_ = ln.Close()
		<-done
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return dedup.NewRedisDeduper(dedup.NewRedisStore(client), time.Minute)
}

func wantSentUnmerged(t *testing.T, out event.Event, elapsed time.Duration) {
	t.Helper()
	if elapsed > hangBound {
		t.Fatalf("critical event took %v, want under %v", elapsed, hangBound)
	}
	if out.DecisionState.Status != event.DecisionSent || out.MergedInto != "" {
		t.Fatalf("status = %s, merged into %q", out.DecisionState.Status, out.MergedInto)
	}
}

func TestCriticalEventIsNotDelayedByAHangingDeduper(t *testing.T) {
	t.Run("workspace", func(t *testing.T) {
		repo, provider := event.NewInMemoryRepository(), &recordingProvider{}
		p := newPipelineWith(repo, provider, []policy.Rule{criticalPRRule}).WithDeduper(hangingDeduper(t))

		start := time.Now()
		out, err := p.Handle(context.Background(), prEvent("c1"))
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("handle: %v", err)
		}
		wantSentUnmerged(t, out, elapsed)
		if len(provider.sent) != 1 {
			t.Fatalf("sends = %d, want 1", len(provider.sent))
		}
		if got := stored(t, repo, "c1").DecisionState.Status; got != event.DecisionSent {
			t.Fatalf("stored status = %s", got)
		}
	})

	t.Run("tenant", func(t *testing.T) {
		r := newTenantRig(t)
		r.withRules(criticalTenantRule())
		r.p.WithDeduper(hangingDeduper(t))

		start := time.Now()
		out, err := r.p.Handle(context.Background(), criticalTenantEvent("tc1"))
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("handle: %v", err)
		}
		wantSentUnmerged(t, out, elapsed)
		if len(r.provider.sent) != 1 {
			t.Fatalf("sends = %d, want 1", len(r.provider.sent))
		}
		if got := r.stored(t, "tc1").Status; got != event.DecisionSent {
			t.Fatalf("stored status = %s", got)
		}
	})
}

func TestStandardDuplicateStillMergesIntoACriticalOriginal(t *testing.T) {
	t.Run("workspace", func(t *testing.T) {
		repo, shared := event.NewInMemoryRepository(), dedup.NewMemoryDeduper(time.Hour)
		critical := newPipelineWith(repo, &recordingProvider{}, []policy.Rule{criticalPRRule}).WithDeduper(shared)
		standard := newPipelineWith(repo, &recordingProvider{}, nil).WithDeduper(shared)

		if _, err := critical.Handle(context.Background(), prEvent("c1")); err != nil {
			t.Fatalf("critical: %v", err)
		}
		out, err := standard.Handle(context.Background(), prEvent("s1"))
		if err != nil {
			t.Fatalf("standard: %v", err)
		}
		if out.DecisionState.Status != event.DecisionMerged || out.MergedInto != "c1" {
			t.Fatalf("status = %s, merged into %q", out.DecisionState.Status, out.MergedInto)
		}
	})

	t.Run("tenant", func(t *testing.T) {
		r := newTenantRig(t)
		r.withRules(criticalTenantRule())
		r.handle(t, criticalTenantEvent("tc1"))

		// The same person, task and text, without the priority that made the first one critical.
		repeat := criticalTenantEvent("tc1")
		repeat.ID, repeat.IdempotencyKey = "ts1", "key-ts1"
		delete(repeat.Payload, "priority")
		out := r.handle(t, repeat)
		if out.DecisionState.Status != event.DecisionMerged || out.MergedInto != "tc1" {
			t.Fatalf("status = %s, merged into %q", out.DecisionState.Status, out.MergedInto)
		}
	})
}
