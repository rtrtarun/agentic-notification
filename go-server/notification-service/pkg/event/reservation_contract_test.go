package event

import (
	"context"
	"errors"
	"testing"
	"time"
)

// reservationStore is the store behaviour the critical path relies on.
type reservationStore interface {
	Save(ctx context.Context, evt Event) error
	Page(ctx context.Context, q PageQuery) ([]Event, bool, error)
	Lookup(ctx context.Context, id string) (ReservationState, error)
	Reserve(ctx context.Context, evt Event, lease time.Duration) error
	Complete(ctx context.Context, evt Event) error
	Release(ctx context.Context, evt Event) error
}

// A negative lease makes a reservation that is already stale, on either store's clock.
const (
	liveLease  = time.Minute
	staleLease = -time.Minute
)

func reservedEvent(id string) Event {
	return Event{
		ID: id, Source: "github", EventType: "security_advisory", AttentionClass: AttentionCritical,
		DecisionState: &DecisionState{Reason: "security", MatchedRule: "security"}, Payload: map[string]any{"n": "1"},
	}
}

func sentEvent(id string) Event {
	e := reservedEvent(id)
	e.DecisionState.Status = DecisionSent
	return e
}

// reservationContract holds every rule a store must keep. prefix keeps ids apart on a shared
// database. It runs on the memory repository always and on PostgreSQL in the integration test.
func reservationContract(t *testing.T, s reservationStore, prefix string) {
	t.Helper()
	ctx := context.Background()
	state := func(t *testing.T, id string, want ReservationState) {
		t.Helper()
		got, err := s.Lookup(ctx, id)
		if err != nil || got != want {
			t.Fatalf("Lookup(%s) = %v, %v; want %v", id, got, err, want)
		}
	}
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	refused := func(t *testing.T, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
	}
	stored := func(t *testing.T, id string) Event {
		t.Helper()
		all, err := allEvents(ctx, s)
		must(t, err)
		for _, e := range all {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("event %s is not stored", id)
		return Event{}
	}

	t.Run("reserve then complete", func(t *testing.T) {
		id := prefix + "complete"
		state(t, id, ReservationAbsent)
		must(t, s.Reserve(ctx, reservedEvent(id), liveLease))
		state(t, id, ReservationInFlight)
		if got := stored(t, id).DecisionState.Status; got != DecisionSending {
			t.Fatalf("reserved status = %q", got)
		}
		refused(t, s.Reserve(ctx, reservedEvent(id), liveLease), ErrReservationHeld)
		done := sentEvent(id)
		done.DecisionState.Reason = "security; sent"
		must(t, s.Complete(ctx, done))
		state(t, id, ReservationDone)
		if got := stored(t, id).DecisionState; got.Status != DecisionSent || got.Reason != "security; sent" {
			t.Fatalf("completed decision = %+v", got)
		}
		refused(t, s.Reserve(ctx, reservedEvent(id), liveLease), ErrReservationDone)
	})

	t.Run("release", func(t *testing.T) {
		id := prefix + "release"
		must(t, s.Reserve(ctx, reservedEvent(id), liveLease))
		must(t, s.Release(ctx, reservedEvent(id)))
		state(t, id, ReservationAbsent)
		must(t, s.Reserve(ctx, reservedEvent(id), liveLease))
	})

	t.Run("stale reservation is taken over", func(t *testing.T) {
		id := prefix + "stale"
		must(t, s.Reserve(ctx, reservedEvent(id), staleLease))
		state(t, id, ReservationStale)
		must(t, s.Reserve(ctx, reservedEvent(id), liveLease))
		state(t, id, ReservationInFlight)
	})

	t.Run("complete and release touch only sending rows", func(t *testing.T) {
		id := prefix + "finished"
		must(t, s.Save(ctx, sentEvent(id)))
		other := sentEvent(id)
		other.DecisionState.Status, other.DecisionState.Reason = DecisionQueued, "changed"
		must(t, s.Complete(ctx, other))
		must(t, s.Release(ctx, other))
		if got := stored(t, id).DecisionState; got.Status != DecisionSent || got.Reason != "security" {
			t.Fatalf("a finished row changed: %+v", got)
		}
		must(t, s.Complete(ctx, sentEvent(prefix+"never")))
		state(t, prefix+"never", ReservationAbsent)
	})

	t.Run("complete and release match the tenant", func(t *testing.T) {
		id := prefix + "tenant"
		mine := reservedEvent(id)
		mine.TenantID, mine.RecipientID = "acme", "u1"
		must(t, s.Reserve(ctx, mine, liveLease))
		must(t, s.Complete(ctx, sentEvent(id)))
		must(t, s.Release(ctx, reservedEvent(id)))
		state(t, id, ReservationInFlight)
		must(t, s.Release(ctx, mine))
		state(t, id, ReservationAbsent)
	})

	t.Run("save takes over a stale reservation only", func(t *testing.T) {
		live, stale := prefix+"save-live", prefix+"save-stale"
		must(t, s.Reserve(ctx, reservedEvent(live), liveLease))
		must(t, s.Reserve(ctx, reservedEvent(stale), staleLease))
		for _, id := range []string{live, stale} {
			e := sentEvent(id)
			e.AttentionClass, e.DecisionState.Status = AttentionStandard, DecisionQueued
			must(t, s.Save(ctx, e))
		}
		state(t, live, ReservationInFlight)
		state(t, stale, ReservationDone)
		if got := stored(t, stale); got.DecisionState.Status != DecisionQueued || got.AttentionClass != AttentionStandard {
			t.Fatalf("saved over stale = %s/%+v", got.AttentionClass, got.DecisionState)
		}
	})
}

func TestInMemoryRepositoryReservationContract(t *testing.T) {
	reservationContract(t, NewInMemoryRepository(), "r-")
}

func TestInMemoryReservationLeaseUsesTheClock(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	r := NewInMemoryRepository().WithClock(func() time.Time { return now })
	if err := r.Reserve(ctx, reservedEvent("c"), 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		after time.Duration
		want  ReservationState
	}{{2 * time.Minute, ReservationInFlight}, {time.Second, ReservationStale}} {
		now = now.Add(step.after)
		if got, err := r.Lookup(ctx, "c"); err != nil || got != step.want {
			t.Fatalf("Lookup = %v, %v; want %v", got, err, step.want)
		}
	}
}
