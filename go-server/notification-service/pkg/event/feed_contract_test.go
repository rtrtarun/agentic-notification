package event

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/pagination"
)

type feedRepo interface {
	Repository
	ListFeed(ctx context.Context, tenantID, userID string, after *pagination.Cursor, limit int) ([]Event, error)
}

func feedEvent(id, tenantID, userID string, inApp bool, status string, at time.Time) Event {
	return Event{
		ID: id, Source: "taskify", EventType: "task.assigned", AttentionClass: AttentionStandard,
		TenantID: tenantID, RecipientID: userID, CreatedAt: at, InApp: inApp,
		Title: "Title " + id, Body: "Body " + id,
		DecisionState: &DecisionState{Status: status, Reason: "rule"}, Payload: map[string]any{"taskId": "T1"},
	}
}

func feedIDs(list []Event) string {
	ids := make([]string, len(list))
	for i, e := range list {
		ids[i] = e.ID
	}
	return strings.Join(ids, ",")
}

// feedContract is what every repository must do for the in-app feed: only the person's in-app
// events of that tenant, newest first with the id breaking ties, merged duplicates left out and
// held, muted and delayed items kept, paging by (created_at, id) that never skips or repeats an
// item. It runs on the memory repository always and on PostgreSQL in the integration test.
func feedContract(t *testing.T, r feedRepo) {
	t.Helper()
	ctx := context.Background()
	base := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	merged := feedEvent("fd-merged", "acme", "u1", true, DecisionMerged, base.Add(5*time.Minute))
	mergedInto := feedEvent("fd-merged-into", "acme", "u1", true, DecisionSent, base.Add(6*time.Minute))
	mergedInto.MergedInto = "fd-new"
	crit := feedEvent("fd-crit", "acme", "u1", true, DecisionSent, base.Add(time.Hour))
	crit.AttentionClass = AttentionCritical
	for _, e := range []Event{
		feedEvent("fd-old", "acme", "u1", true, DecisionSent, base),
		feedEvent("fd-new", "acme", "u1", true, DecisionSent, base.Add(time.Minute)),
		feedEvent("fd-held", "acme", "u1", true, DecisionDigest, base.Add(2*time.Minute)),
		feedEvent("fd-delayed", "acme", "u1", true, DecisionDelayed, base.Add(3*time.Minute)),
		feedEvent("fd-queued", "acme", "u1", true, DecisionQueued, base.Add(4*time.Minute)),
		merged, mergedInto, crit,
		feedEvent("fd-email-only", "acme", "u1", false, DecisionSent, base.Add(7*time.Minute)),
		feedEvent("fd-other-user", "acme", "u2", true, DecisionSent, base.Add(8*time.Minute)),
		feedEvent("fd-other-tenant", "globex", "u1", true, DecisionSent, base.Add(9*time.Minute)),
		{ID: "fd-workspace", Source: "github", EventType: "push", AttentionClass: AttentionStandard, InApp: true, CreatedAt: base.Add(10 * time.Minute), Payload: map[string]any{}},
	} {
		if err := r.Save(ctx, e); err != nil {
			t.Fatalf("save %s: %v", e.ID, err)
		}
	}

	t.Run("lists only the person's in-app items, newest first", func(t *testing.T) {
		got, err := r.ListFeed(ctx, "acme", "u1", nil, 50)
		want := "fd-crit,fd-queued,fd-delayed,fd-held,fd-new,fd-old"
		if err != nil || feedIDs(got) != want {
			t.Fatalf("ListFeed = %q, %v; want %q", feedIDs(got), err, want)
		}
		first := got[0]
		if first.AttentionClass != AttentionCritical || first.DecisionState == nil || first.DecisionState.Status != DecisionSent {
			t.Errorf("critical item = %+v", first)
		}
		if first.Title != "Title fd-crit" || first.Body != "Body fd-crit" || first.Payload["taskId"] != "T1" ||
			first.TenantID != "acme" || first.RecipientID != "u1" || first.CreatedAt.IsZero() {
			t.Errorf("item fields = %+v", first)
		}
		if got[3].DecisionState == nil || got[3].DecisionState.Status != DecisionDigest {
			t.Errorf("held item status = %+v", got[3].DecisionState)
		}
	})

	t.Run("another tenant, another person, the workspace and nobody see nothing of it", func(t *testing.T) {
		for name, c := range map[string][2]string{
			"another person":      {"acme", "u2"},
			"another tenant":      {"globex", "u1"},
			"workspace":           {"default", "u1"},
			"workspace no user":   {"default", ""},
			"unknown":             {"acme", "nobody"},
			"empty person":        {"acme", ""},
			"case differs":        {"ACME", "u1"},
			"person case differs": {"acme", "U1"},
		} {
			got, err := r.ListFeed(ctx, c[0], c[1], nil, 50)
			switch name {
			case "another person":
				if err != nil || feedIDs(got) != "fd-other-user" {
					t.Errorf("%s = %q, %v", name, feedIDs(got), err)
				}
			case "another tenant":
				if err != nil || feedIDs(got) != "fd-other-tenant" {
					t.Errorf("%s = %q, %v", name, feedIDs(got), err)
				}
			default:
				if err != nil || len(got) != 0 {
					t.Errorf("%s = %q, %v; want nothing", name, feedIDs(got), err)
				}
			}
		}
	})

	t.Run("a cursor and a limit page through the list", func(t *testing.T) {
		got, err := r.ListFeed(ctx, "acme", "u1", nil, 2)
		if err != nil || feedIDs(got) != "fd-crit,fd-queued" {
			t.Fatalf("page 1 = %q, %v", feedIDs(got), err)
		}
		cur := pagination.Cursor{At: got[1].CreatedAt, ID: got[1].ID}
		got, err = r.ListFeed(ctx, "acme", "u1", &cur, 2)
		if err != nil || feedIDs(got) != "fd-delayed,fd-held" {
			t.Fatalf("page 2 = %q, %v", feedIDs(got), err)
		}
		if got, err := r.ListFeed(ctx, "acme", "u1", nil, 0); err != nil || len(got) != 0 {
			t.Errorf("limit 0 = %q, %v", feedIDs(got), err)
		}
	})

	t.Run("equal times page without skipping or repeating, while new items arrive", func(t *testing.T) {
		at := base.Add(24 * time.Hour)
		const total, pageSize = 50, 7
		want := map[string]bool{}
		for i := 0; i < total; i++ {
			id := fmt.Sprintf("tie-%02d", i)
			want[id] = true
			if err := r.Save(ctx, feedEvent(id, "tieco", "u1", true, DecisionSent, at)); err != nil {
				t.Fatal(err)
			}
		}
		seen := map[string]bool{}
		var after *pagination.Cursor
		for page := 0; ; page++ {
			got, err := r.ListFeed(ctx, "tieco", "u1", after, pageSize)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range got {
				if seen[e.ID] {
					t.Fatalf("%s listed twice", e.ID)
				}
				seen[e.ID] = true
				delete(want, e.ID)
			}
			// New items arrive between pages: they are newer than the cursor, so they must not
			// shift the pages already walked.
			if err := r.Save(ctx, feedEvent(fmt.Sprintf("arrival-%02d", page), "tieco", "u1", true, DecisionSent, at.Add(time.Hour))); err != nil {
				t.Fatal(err)
			}
			if len(got) < pageSize {
				break
			}
			last := got[len(got)-1]
			after = &pagination.Cursor{At: last.CreatedAt, ID: last.ID}
		}
		if len(want) != 0 {
			t.Fatalf("skipped items: %v", want)
		}
		for id := range seen {
			if !strings.HasPrefix(id, "tie-") {
				t.Errorf("%s arrived after the walk began but was listed", id)
			}
		}
		// Newest first with the id breaking ties.
		all, err := r.ListFeed(ctx, "tieco", "u1", nil, 200)
		if err != nil || len(all) != total+8 {
			t.Fatalf("all = %d, %v", len(all), err)
		}
		for i := 1; i < len(all); i++ {
			prev, cur := all[i-1], all[i]
			if !pagination.Newer(prev.CreatedAt, prev.ID, cur.CreatedAt, cur.ID) {
				t.Fatalf("order broken at %d: %s then %s", i, prev.ID, cur.ID)
			}
		}
	})
}

// baseFeedTime is a fixed instant for tests that only need some time.
var baseFeedTime = time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)

func TestInMemoryListFeedHonoursCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewInMemoryRepository().ListFeed(ctx, "acme", "u1", nil, 5); err == nil {
		t.Fatal("a cancelled context must be an error")
	}
}
