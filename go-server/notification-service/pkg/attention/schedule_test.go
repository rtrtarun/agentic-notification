package attention

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/schedule"
)

type brokenLeases struct{ err error }

func (b brokenLeases) Acquire(context.Context, string, string, time.Duration, time.Duration) (bool, error) {
	return false, b.err
}
func (b brokenLeases) Release(context.Context, string, string) error { return b.err }

func oneHeld() []event.Event {
	return []event.Event{held("a", "star", t0.Add(time.Hour), event.DecisionDigest, nil)}
}

func TestGenerateIsRefusedWhileTheLeaseIsHeld(t *testing.T) {
	leases := schedule.NewMemoryStore()
	g, store := newGen(oneHeld(), nil)
	g.WithLeases(leases)
	release, ok, err := schedule.Take(ctx, leases, schedule.DigestWorkspace, time.Minute, 0)
	if err != nil || !ok {
		t.Fatalf("take = %v %v", ok, err)
	}
	if _, made, err := g.Generate(ctx, "sam"); made || !errors.Is(err, ErrDigestInProgress) {
		t.Fatalf("generate = %v %v", made, err)
	}
	if list, _ := store.List(ctx, 1); len(list) != 0 {
		t.Fatal("nothing may be stored")
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, made, err := g.Generate(ctx, "sam"); !made || err != nil {
		t.Fatalf("after release = %v %v", made, err)
	}
}

func TestOneScheduledDigestForTwoReplicasInAnInterval(t *testing.T) {
	leases := schedule.NewMemoryStore()
	first, _ := newGen(oneHeld(), nil)
	second, secondStore := newGen(oneHeld(), nil)
	first.WithLeases(leases)
	second.WithLeases(leases)

	if _, made, taken, err := first.leased(ctx, "schedule", time.Hour); !made || !taken || err != nil {
		t.Fatalf("first = %v %v %v", made, taken, err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, made, taken, err := second.leased(ctx, "schedule", time.Hour); made || taken || err != nil {
		t.Fatalf("second = %v %v %v", made, taken, err)
	}
	if list, _ := secondStore.List(ctx, 1); len(list) != 0 {
		t.Fatal("the second replica made a digest")
	}
	if _, made, err := second.Generate(ctx, "sam"); !made || err != nil {
		t.Fatalf("a request does not wait for the interval: %v %v", made, err)
	}
}

func TestALeaseStoreFailureSkipsTheDigest(t *testing.T) {
	down := errors.New("down")
	g, store := newGen(oneHeld(), nil)
	g.WithLeases(brokenLeases{down})
	if _, made, err := g.Generate(ctx, "sam"); made || !errors.Is(err, down) {
		t.Fatalf("generate = %v %v", made, err)
	}
	c, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	NewScheduler(g, 10*time.Millisecond, nil).Run(c)
	if list, _ := store.List(ctx, 1); len(list) != 0 {
		t.Fatal("a run without a lease stored a digest")
	}
}
