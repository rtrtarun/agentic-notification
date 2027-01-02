package event

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Two hosted workspace tenants, as pkg/orgs makes them.
const (
	hostedA = "~aaaaaaaaaaaaaaaaaaaaaaaaaa"
	hostedB = "~bbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// workspaceRepo is a repository that gives a view for each workspace.
type workspaceRepo[R Repository] interface {
	Repository
	ForTenant(tenantID string) (R, error)
}

// workspaceEvent is one step of an agent run in workspace tenant.
func workspaceEvent(id, tenant string, at time.Time) Event {
	return Event{
		ID: id, Source: "agent", EventType: "step", TenantID: tenant, TraceID: "run-" + id[:2],
		AttentionClass: AttentionStandard, CreatedAt: at,
		DecisionState: &DecisionState{Status: DecisionDigest, Reason: "rule"}, Payload: map[string]any{},
	}
}

// workspaceContract: each view of a repository reads only the events of its own workspace. The
// default view never sees a hosted event, and a hosted view never sees an event of the default
// workspace, of another hosted workspace or of an app tenant. It runs on the memory repository
// always and on PostgreSQL in the integration test.
func workspaceContract[R Repository](t *testing.T, r workspaceRepo[R]) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	for _, e := range []Event{
		workspaceEvent("d1-default", "", at),
		workspaceEvent("a1-hosted", hostedA, at.Add(time.Second)),
		workspaceEvent("b1-hosted", hostedB, at.Add(2*time.Second)),
		tenantEvent("t1-app", DecisionQueued, false),
	} {
		if err := r.Save(ctx, e); err != nil {
			t.Fatalf("save %s: %v", e.ID, err)
		}
	}
	a, err := r.ForTenant(hostedA)
	if err != nil {
		t.Fatal(err)
	}
	def, err := r.ForTenant(DefaultTenant)
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name  string
		view  Repository
		mine  string
		other []string
	}{
		{"default", r, "d1-default", []string{"a1-hosted", "b1-hosted", "t1-app"}},
		{"default view", def, "d1-default", []string{"a1-hosted", "b1-hosted", "t1-app"}},
		{"hosted", a, "a1-hosted", []string{"d1-default", "b1-hosted", "t1-app"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, err := allEvents(ctx, c.view); err != nil || idsOf(got) != c.mine {
				t.Fatalf("List = %q, %v", idsOf(got), err)
			}
			if got, _, err := c.view.Page(ctx, PageQuery{Limit: 10}); err != nil || idsOf(got) != c.mine {
				t.Fatalf("Page = %q, %v", idsOf(got), err)
			}
			if got, err := c.view.GetMany(ctx, append([]string{c.mine}, c.other...)); err != nil || idsOf(got) != c.mine {
				t.Fatalf("GetMany = %q, %v", idsOf(got), err)
			}
			if _, err := c.view.Get(ctx, c.mine); err != nil {
				t.Fatalf("Get(mine) = %v", err)
			}
			for _, id := range c.other {
				if _, err := c.view.Get(ctx, id); !errors.Is(err, ErrNotFound) {
					t.Fatalf("Get(%s) = %v, want ErrNotFound", id, err)
				}
			}
			ids, err := c.view.RecentTraceIDs(ctx, 10)
			if err != nil || len(ids) != 1 || ids[0] != "run-"+c.mine[:2] {
				t.Fatalf("RecentTraceIDs = %v, %v", ids, err)
			}
			steps, err := c.view.TraceSteps(ctx, []string{"run-d1", "run-a1", "run-b1"})
			if err != nil || idsOf(steps) != c.mine {
				t.Fatalf("TraceSteps = %q, %v", idsOf(steps), err)
			}
			held, err := c.view.Held(ctx, HeldCursor{At: at.Add(-time.Hour)}, at.Add(time.Hour), 10)
			if err != nil || idsOf(held) != c.mine {
				t.Fatalf("Held = %q, %v", idsOf(held), err)
			}
			sum, err := c.view.SourceSummary(ctx, "agent", 5)
			if err != nil || sum.Total != 1 {
				t.Fatalf("SourceSummary = %+v, %v", sum, err)
			}
		})
	}

	t.Run("an id that is not a workspace is refused", func(t *testing.T) {
		for _, id := range []string{"", "acme", "~short", "~AAAAAAAAAAAAAAAAAAAAAAAAAA", "~aaaaaaaaaaaaaaaaaaaaaaaaa1"} {
			if _, err := r.ForTenant(id); !errors.Is(err, ErrNotAWorkspace) {
				t.Fatalf("ForTenant(%q) = %v", id, err)
			}
		}
	})
	t.Run("Exists still sees every tenant", func(t *testing.T) {
		if ok, err := a.Exists(ctx, "d1-default"); err != nil || !ok {
			t.Fatalf("Exists = %v, %v", ok, err)
		}
	})
}

func TestMemoryWorkspaceContract(t *testing.T) {
	workspaceContract[*InMemoryRepository](t, NewInMemoryRepository())
}

func TestIsHostedTenant(t *testing.T) {
	for id, want := range map[string]bool{
		hostedA: true, "~234567abcdefghijklmnopqrst": true,
		DefaultTenant: false, "": false, "acme": false, "~": false, hostedA + "a": false, "~aaaaaaaaaaaaaaaaaaaaaaaaa0": false,
	} {
		if got := IsHostedTenant(id); got != want {
			t.Errorf("IsHostedTenant(%q) = %v, want %v", id, got, want)
		}
	}
}
