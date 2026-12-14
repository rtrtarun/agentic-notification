package feedback

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

type signalCounter interface {
	CountTenantSignals(ctx context.Context, tenantID string, since time.Time) (map[SignalScope]SignalCounts, error)
}

// signalCounterContract is the behaviour every counter must have. The memory counter and the grouped
// SQL query of PostgresStore run it on one fixture, so the two cannot drift: only a tenant's own
// attributed signals about its own non-critical events count, grouped by source and event type
// without case, inside the window.
func signalCounterContract(t *testing.T, store TenantStore, events interface {
	Save(ctx context.Context, evt event.Event) error
}, counter signalCounter) {
	t.Helper()
	ctx := context.Background()
	at := func(m int) time.Time { return contractNow.Add(time.Duration(m) * time.Minute) }
	since := at(0)

	save := func(id, tenantID, userID, source, eventType, class string) {
		t.Helper()
		err := events.Save(ctx, event.Event{
			ID: id, Source: source, EventType: eventType, AttentionClass: class, TenantID: tenantID, RecipientID: userID,
			IdempotencyKey: "k-" + id, CreatedAt: at(-60), Payload: map[string]any{},
			DecisionState: &event.DecisionState{Status: event.DecisionSent},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	save("n1", "acme", "u1", "taskify", "task.assigned", event.AttentionStandard)
	save("n2", "acme", "u2", "Taskify", "Task.Assigned", event.AttentionBackground)
	save("n3", "acme", "u1", "taskify", "task.assigned", event.AttentionCritical)
	save("n5", "acme", "u1", "taskify", "task.commented", event.AttentionStandard)
	save("n-g", "globex", "u1", "taskify", "task.assigned", event.AttentionStandard)

	row := func(id, tenantID, userID, action, eventID string, when time.Time) {
		t.Helper()
		f := EventFeedback{ID: id, EventID: eventID, UserID: userID, Action: action, CreatedAt: when}
		if action == SignalSnoozed {
			f.SnoozeDuration = "2h"
		}
		if added, err := store.AddTenant(ctx, tenantID, f); err != nil || !added {
			t.Fatalf("AddTenant %s = %v, %v", id, added, err)
		}
	}
	row("sc-1", "acme", "u1", SignalOpened, "n1", at(1))
	row("sc-2", "acme", "u2", SignalDismissed, "n2", at(2))
	row("sc-3", "acme", "u1", SignalActed, "n1", at(3))
	row("sc-4", "acme", "u1", SignalSnoozed, "n1", at(4))
	row("sc-5", "acme", "u1", SignalDismissed, "n3", at(5)) // a critical event: never counted
	row("sc-6", "acme", "u1", SignalOpened, "", at(6))      // unattributed: never counted
	row("sc-7", "acme", "u1", SignalOpened, "n5", at(-5))   // before the window
	row("sc-8", "acme", "u1", SignalOpened, "n5", at(7))
	row("sc-9", "acme", "u1", SignalOpened, "n-g", at(8))   // another tenant's event: never counted for acme
	row("sc-10", "globex", "u1", SignalMuted, "n-g", at(9)) // globex's own
	row("sc-11", "acme", "u1", SignalMuted, "gone", at(10)) // an event that no longer exists

	got, err := counter.CountTenantSignals(ctx, "acme", since)
	if err != nil {
		t.Fatal(err)
	}
	want := map[SignalScope]SignalCounts{
		NewSignalScope("taskify", "task.assigned"):  {Positive: 2, Negative: 1, Snoozed: 1, Signals: 4, People: 2},
		NewSignalScope("taskify", "task.commented"): {Positive: 1, Signals: 1, People: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("acme = %+v, want %+v", got, want)
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("acme %v = %+v, want %+v", k, got[k], w)
		}
	}

	t.Run("another tenant counts only its own", func(t *testing.T) {
		globex, err := counter.CountTenantSignals(ctx, "globex", since)
		if err != nil || len(globex) != 1 || globex[NewSignalScope("taskify", "task.assigned")] != (SignalCounts{Negative: 1, Signals: 1, People: 1}) {
			t.Fatalf("globex = %+v %v", globex, err)
		}
		if none, err := counter.CountTenantSignals(ctx, "nobody", since); err != nil || len(none) != 0 {
			t.Fatalf("nobody = %+v %v", none, err)
		}
	})

	t.Run("a later window start drops older signals", func(t *testing.T) {
		later, err := counter.CountTenantSignals(ctx, "acme", at(4))
		if err != nil {
			t.Fatal(err)
		}
		if later[NewSignalScope("taskify", "task.assigned")] != (SignalCounts{Snoozed: 1, Signals: 1, People: 1}) || later[NewSignalScope("taskify", "task.commented")].Signals != 1 {
			t.Fatalf("later = %+v", later)
		}
	})
}

func TestMemoryTenantSignalCounterContract(t *testing.T) {
	store, events := NewMemoryStore(), event.NewInMemoryRepository()
	signalCounterContract(t, store, events, NewTenantSignalCounter(store, events))
}

type failingTenantStore struct{ TenantStore }

func (failingTenantStore) ListTenant(context.Context, string, Filter) ([]EventFeedback, error) {
	return nil, errors.New("down")
}

type failingTenantEvents struct{ TenantEvents }

func (failingTenantEvents) GetForRecipient(context.Context, string, string, string) (event.Event, bool, error) {
	return event.Event{}, false, errors.New("down")
}

func TestTenantSignalCounterWrapsErrors(t *testing.T) {
	_, err := NewTenantSignalCounter(failingTenantStore{}, nil).CountTenantSignals(context.Background(), "acme", time.Time{})
	if err == nil || !strings.Contains(err.Error(), "count tenant signals") {
		t.Fatalf("store error = %v", err)
	}
	store := NewMemoryStore()
	if _, err := store.AddTenant(context.Background(), "acme", EventFeedback{ID: "x", EventID: "n1", UserID: "u1", Action: SignalOpened, CreatedAt: contractNow}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewTenantSignalCounter(store, failingTenantEvents{}).CountTenantSignals(context.Background(), "acme", time.Time{}); err == nil || !strings.Contains(err.Error(), "count tenant signals") {
		t.Fatalf("event lookup error = %v", err)
	}
	if _, err := NewPostgresStore(&recordingDB{qerr: errors.New("down")}).CountTenantSignals(context.Background(), "acme", time.Time{}); err == nil || !strings.Contains(err.Error(), "count tenant signals") {
		t.Fatalf("postgres error = %v", err)
	}
}
