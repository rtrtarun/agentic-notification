package inbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

// Two hosted workspace tenants, as pkg/orgs makes them.
const (
	hostedA = "~aaaaaaaaaaaaaaaaaaaaaaaaaa"
	hostedB = "~bbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// workspaceStores is the store of the console workspace and the store of hosted workspace A,
// over the same events.
type workspaceStores struct {
	events      eventSaver
	state       Repository
	def, hosted Store
}

// workspaceIsolation: the store of a workspace reads only its own notifications. Each event
// shares a thread, so a leak shows in the related list too.
func workspaceIsolation(t *testing.T, w workspaceStores) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	mk := func(id, tenant string, n int) event.Event {
		return event.Event{
			ID: id, Source: "agent", EventType: "step", TenantID: tenant, ThreadID: "shared", Repository: "acme/repo",
			AttentionClass: event.AttentionStandard, CreatedAt: at.Add(time.Duration(n) * time.Second),
			DecisionState: &event.DecisionState{Status: event.DecisionSent, Reason: "rule"}, Payload: map[string]any{},
		}
	}
	for _, e := range []event.Event{mk("ws-default", "", 0), mk("ws-a", hostedA, 1), mk("ws-b", hostedB, 2)} {
		if err := w.events.Save(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.state.AppendTrail(ctx, "ws-b", TrailEntry{Step: "read", At: at}); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name   string
		store  Store
		mine   string
		others []string
	}{
		{"default", w.def, "ws-default", []string{"ws-a", "ws-b"}},
		{"hosted", w.hosted, "ws-a", []string{"ws-default", "ws-b"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			page, err := c.store.Page(ctx, Query{PageSize: 50})
			if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != c.mine {
				t.Fatalf("Page = %+v, %v", page, err)
			}
			counts, err := c.store.Counts(ctx, at)
			if err != nil || counts.All != 1 {
				t.Fatalf("Counts = %+v, %v", counts, err)
			}
			detail, err := c.store.Get(ctx, c.mine)
			if err != nil {
				t.Fatalf("Get(mine) = %v", err)
			}
			if len(detail.Related) != 0 {
				t.Fatalf("Related = %+v, want none from other workspaces", detail.Related)
			}
			for _, id := range c.others {
				if _, err := c.store.Find(ctx, id); !errors.Is(err, ErrNotFound) {
					t.Fatalf("Find(%s) = %v", id, err)
				}
				if _, err := c.store.Get(ctx, id); !errors.Is(err, ErrNotFound) {
					t.Fatalf("Get(%s) = %v", id, err)
				}
			}
		})
	}
}

func TestMemoryStoreWorkspaceIsolation(t *testing.T) {
	events, state := event.NewInMemoryRepository(), NewMemoryRepository()
	view, err := events.ForTenant(hostedA)
	if err != nil {
		t.Fatal(err)
	}
	workspaceIsolation(t, workspaceStores{
		events: events, state: state,
		def: NewMemoryStore(events, state), hosted: NewMemoryStore(view, state),
	})
}

func TestPostgresStoreForTenantRefusesOtherIDs(t *testing.T) {
	for _, id := range []string{"", "acme", "~x"} {
		if _, err := NewPostgresStore(nil).ForTenant(id); !errors.Is(err, event.ErrNotAWorkspace) {
			t.Fatalf("ForTenant(%q) = %v", id, err)
		}
	}
}
