package pipeline

import (
	"context"
	"errors"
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

		out := r.handle(t, standardRepeat("tc1", "ts1"))
		if out.DecisionState.Status != event.DecisionMerged || out.MergedInto != "tc1" {
			t.Fatalf("status = %s, merged into %q", out.DecisionState.Status, out.MergedInto)
		}
	})
}

// spyDeduper is a memory deduper that runs onCheck after recording an event, for critical events.
type spyDeduper struct {
	*dedup.MemoryDeduper
	onCheck func(context.Context) error
}

func (d *spyDeduper) Check(ctx context.Context, evt event.Event) (dedup.Result, error) {
	res, err := d.MemoryDeduper.Check(ctx, evt)
	if err != nil || evt.AttentionClass != event.AttentionCritical {
		return res, err
	}
	return res, d.onCheck(ctx)
}

// standardRepeat is the same person, task and text as criticalTenantEvent(of), without the
// priority that made that one critical.
func standardRepeat(of, id string) event.Event {
	repeat := criticalTenantEvent(of)
	repeat.ID, repeat.IdempotencyKey = id, "key-"+id
	delete(repeat.Payload, "priority")
	return repeat
}

// deafLookup answers the redelivery check of a cancelled request, so the request reaches dedup
// as one whose sender hung up just after that check.
type deafLookup struct{ EventStore }

func (d deafLookup) Lookup(ctx context.Context, id string) (event.ReservationState, error) {
	return d.EventStore.Lookup(context.WithoutCancel(ctx), id)
}

func TestCriticalDedupCheckSurvivesACancelledRequest(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	live := func(t *testing.T) *spyDeduper {
		return &spyDeduper{MemoryDeduper: dedup.NewMemoryDeduper(time.Hour), onCheck: func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				t.Errorf("dedup context is done: %v", err)
			}
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 250*time.Millisecond {
				t.Errorf("dedup deadline = %v (set %v), want at most 250ms away", time.Until(deadline), ok)
			}
			return nil
		}}
	}
	wantMerged := func(t *testing.T, out event.Event, into string) {
		t.Helper()
		if out.DecisionState.Status != event.DecisionMerged || out.MergedInto != into {
			t.Fatalf("status = %s, merged into %q", out.DecisionState.Status, out.MergedInto)
		}
	}

	t.Run("workspace", func(t *testing.T) {
		repo, shared := event.NewInMemoryRepository(), live(t)
		critical := newPipelineWith(deafLookup{repo}, &recordingProvider{}, []policy.Rule{criticalPRRule}).WithDeduper(shared)
		standard := newPipelineWith(repo, &recordingProvider{}, nil).WithDeduper(shared)

		if _, err := critical.Handle(cancelled, prEvent("c1")); err != nil {
			t.Fatalf("critical: %v", err)
		}
		out, err := standard.Handle(context.Background(), prEvent("s1"))
		if err != nil {
			t.Fatalf("standard: %v", err)
		}
		wantMerged(t, out, "c1")
	})

	t.Run("tenant", func(t *testing.T) {
		r := newTenantRig(t)
		r.withRules(criticalTenantRule())
		r.p.WithDeduper(live(t))
		r.p.eventRepo = deafLookup{r.p.eventRepo}

		if _, err := r.p.Handle(cancelled, criticalTenantEvent("tc1")); err != nil {
			t.Fatalf("critical: %v", err)
		}
		wantMerged(t, r.handle(t, standardRepeat("tc1", "ts1")), "tc1")
	})
}

func TestFailedCriticalSendAfterADedupTimeoutForgetsTheKey(t *testing.T) {
	// The store records the key, but its reply does not come before the deadline.
	lateReply := func() *spyDeduper {
		return &spyDeduper{MemoryDeduper: dedup.NewMemoryDeduper(time.Hour), onCheck: func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(testWait):
				return errors.New("the dedup check was never bounded")
			}
		}}
	}
	sendFailed := errors.New("provider down")
	wantNotMerged := func(t *testing.T, out event.Event) {
		t.Helper()
		status := out.DecisionState.Status
		if out.MergedInto != "" || (status != event.DecisionSent && status != event.DecisionQueued) {
			t.Fatalf("status = %s, merged into %q; want sent or queued", status, out.MergedInto)
		}
	}

	t.Run("workspace", func(t *testing.T) {
		repo, shared := event.NewInMemoryRepository(), lateReply()
		critical := newPipelineWith(repo, failingProvider{err: sendFailed}, []policy.Rule{criticalPRRule}).WithDeduper(shared)
		standard := newPipelineWith(repo, &recordingProvider{}, nil).WithDeduper(shared)

		if _, err := critical.Handle(context.Background(), prEvent("c1")); !errors.Is(err, sendFailed) {
			t.Fatalf("critical err = %v, want the send failure", err)
		}
		out, err := standard.Handle(context.Background(), prEvent("s1"))
		if err != nil {
			t.Fatalf("standard: %v", err)
		}
		wantNotMerged(t, out)
	})

	t.Run("tenant", func(t *testing.T) {
		r := newTenantRig(t)
		r.withRules(criticalTenantRule())
		r.p.WithDeduper(lateReply())
		r.provider.failWith = sendFailed

		if _, err := r.p.Handle(context.Background(), criticalTenantEvent("tc1")); !errors.Is(err, sendFailed) {
			t.Fatalf("critical err = %v, want the send failure", err)
		}
		r.provider.failWith = nil
		wantNotMerged(t, r.handle(t, standardRepeat("tc1", "ts1")))
	})
}
