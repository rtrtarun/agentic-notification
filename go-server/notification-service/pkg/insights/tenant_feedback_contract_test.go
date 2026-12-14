package insights

import (
	"context"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

// fbBoth is a feedback store with the console and the tenant side, as both implementations have.
type fbBoth interface {
	feedback.Store
	feedback.TenantStore
}

var (
	// fixtureSince is the start of the report period in the fixture.
	fixtureSince = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	fixtureTenant = "fbk-acme"
	otherTenant   = "fbk-globex"
)

func str(s string) *string { return &s }

// fixtureEvent builds a tenant event of the fixture.
func fixtureEvent(id, tenantID, eventType, class, status, user string, at time.Time, labels any) event.Event {
	payload := map[string]any{"taskId": id}
	if labels != nil {
		payload["labels"] = labels
	}
	return event.Event{
		ID: id, Source: "taskify", EventType: eventType, AttentionClass: class,
		TenantID: tenantID, RecipientID: user, CreatedAt: at,
		DecisionState: &event.DecisionState{Status: status, Reason: "fixture"},
		Payload:       payload,
	}
}

// seedFixture stores the hand-counted fixture. The expected report is wantFixture.
func seedFixture(t *testing.T, events event.Repository, fb fbBoth) {
	t.Helper()
	ctx := context.Background()
	in := fixtureSince.Add(time.Hour)
	evts := []event.Event{
		// Two labels: counts in both rows.
		fixtureEvent("fx-1", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionSent, "u1", in, []any{"backend", "ui"}),
		fixtureEvent("fx-2", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionQueued, "u2", in, []any{"backend"}),
		// A label repeated in one notification counts once; merged is not delivered.
		fixtureEvent("fx-3", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionMerged, "u3", in, []any{"backend", "backend"}),
		// No labels, held for a digest: the null row, not delivered.
		fixtureEvent("fx-4", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionDigest, "u1", in, nil),
		// An empty list: the null row.
		fixtureEvent("fx-5", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionSent, "u2", in, []any{}),
		// Non-string items are ignored.
		fixtureEvent("fx-6", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionSent, "u3", in, []any{42, nil, "ui", true, map[string]any{"a": "b"}}),
		// Malformed labels (a scalar, an object) fall back to the null row without an error.
		fixtureEvent("fx-7", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionSent, "u4", in, "backend"),
		fixtureEvent("fx-8", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionQueued, "u5", in, map[string]any{"backend": true}),
		// Critical events are counted like any other.
		fixtureEvent("fx-9", fixtureTenant, "task.escalated", event.AttentionCritical, event.DecisionSent, "u1", in, []any{"backend"}),
		// Before since: excluded with its feedback.
		fixtureEvent("fx-10", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionSent, "u9", fixtureSince.Add(-time.Hour), []any{"backend"}),
		// Exactly at since: included. Delayed is not delivered.
		fixtureEvent("fx-11", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionDelayed, "u1", fixtureSince, []any{"ui"}),
		// Label order is bytewise: "Zeta" before "alpha".
		fixtureEvent("fx-12", fixtureTenant, "task.assigned", event.AttentionStandard, event.DecisionSent, "u6", in, []any{"alpha", "Zeta"}),
		// Another tenant's and the console's rows, same type and label, must never count.
		fixtureEvent("fx-g", otherTenant, "task.assigned", event.AttentionStandard, event.DecisionSent, "u1", in, []any{"backend"}),
		{
			ID: "fx-console", Source: "github", EventType: "task.assigned", AttentionClass: event.AttentionStandard, CreatedAt: in,
			DecisionState: &event.DecisionState{Status: event.DecisionSent}, Payload: map[string]any{"labels": []any{"backend"}},
		},
	}
	for _, e := range evts {
		if err := events.Save(ctx, e); err != nil {
			t.Fatalf("save %s: %v", e.ID, err)
		}
	}
	sig := func(id, tenantID, eventID, user, action string) {
		f := feedback.EventFeedback{ID: id, EventID: eventID, UserID: user, Action: action, Source: "taskify", EventType: "task.assigned", CreatedAt: in}
		if _, err := fb.AddTenant(ctx, tenantID, f); err != nil {
			t.Fatalf("add feedback %s: %v", id, err)
		}
	}
	sig("s-01", fixtureTenant, "fx-1", "u1", feedback.SignalActed)
	sig("s-02", fixtureTenant, "fx-1", "u1", feedback.SignalActed) // a repeat counts once
	sig("s-03", fixtureTenant, "fx-1", "u7", feedback.SignalActed) // another person, still once
	sig("s-04", fixtureTenant, "fx-1", "u1", feedback.SignalDismissed)
	sig("s-05", fixtureTenant, "fx-2", "u2", feedback.SignalSnoozed)
	sig("s-06", fixtureTenant, "fx-2", "u2", feedback.SignalMuted)
	sig("s-07", fixtureTenant, "fx-3", "u3", feedback.SignalActed)
	sig("s-08", fixtureTenant, "fx-5", "u2", feedback.SignalOpened) // opened is not one of the counts
	sig("s-09", fixtureTenant, "fx-6", "u3", feedback.SignalDismissed)
	sig("s-10", fixtureTenant, "fx-9", "u1", feedback.SignalActed)
	sig("s-11", fixtureTenant, "fx-9", "u1", feedback.SignalMuted)
	sig("s-12", fixtureTenant, "fx-10", "u9", feedback.SignalActed)   // its notification is before since
	sig("s-13", fixtureTenant, "fx-11", "u1", feedback.SignalSnoozed) // the feedback's time is not what counts
	sig("s-14", fixtureTenant, "", "u1", feedback.SignalActed)        // unattributed
	sig("s-15", otherTenant, "fx-g", "u1", feedback.SignalActed)
	if err := fb.Add(ctx, feedback.EventFeedback{ID: "s-console", EventID: "fx-console", Action: feedback.ActionDismissed, CreatedAt: in}); err != nil {
		t.Fatal(err)
	}
}

// wantFixture is the report of the fixture, counted by hand.
func wantFixture() []FeedbackGroup {
	return []FeedbackGroup{
		// fx-4 (digest), fx-5, fx-7, fx-8: delivered fx-5, fx-7, fx-8; recipients u1, u2, u4, u5.
		{EventType: "task.assigned", Label: nil, Delivered: 3, Users: 4},
		// fx-12 only.
		{EventType: "task.assigned", Label: str("Zeta"), Delivered: 1, Users: 1},
		{EventType: "task.assigned", Label: str("alpha"), Delivered: 1, Users: 1},
		// fx-1, fx-2, fx-3: delivered fx-1, fx-2; acted fx-1, fx-3; dismissed fx-1; muted fx-2; snoozed fx-2; u1, u2, u3.
		{EventType: "task.assigned", Label: str("backend"), Delivered: 2, Acted: 2, Dismissed: 1, Muted: 1, Snoozed: 1, Users: 3},
		// fx-1, fx-6, fx-11: delivered fx-1, fx-6; acted fx-1; dismissed fx-1, fx-6; snoozed fx-11; u1, u3.
		{EventType: "task.assigned", Label: str("ui"), Delivered: 2, Acted: 1, Dismissed: 2, Snoozed: 1, Users: 2},
		// fx-9, critical: counted like any other.
		{EventType: "task.escalated", Label: str("backend"), Delivered: 1, Acted: 1, Muted: 1, Users: 1},
	}
}

func labelText(l *string) string {
	if l == nil {
		return "<null>"
	}
	return *l
}

func sameGroups(t *testing.T, got, want []FeedbackGroup) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d groups, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.EventType != w.EventType || labelText(g.Label) != labelText(w.Label) ||
			g.Delivered != w.Delivered || g.Acted != w.Acted || g.Dismissed != w.Dismissed ||
			g.Muted != w.Muted || g.Snoozed != w.Snoozed || g.Users != w.Users {
			t.Errorf("group %d = %s/%s %+v, want %s/%s %+v", i, g.EventType, labelText(g.Label), g, w.EventType, labelText(w.Label), w)
		}
	}
}

// tenantFeedbackContract is what every TenantFeedbackStore must count. It runs on the memory store
// always and on PostgreSQL in the integration test, over the same hand-counted fixture.
func tenantFeedbackContract(t *testing.T, events event.Repository, fb fbBoth, store TenantFeedbackStore) {
	t.Helper()
	ctx := context.Background()
	seedFixture(t, events, fb)

	t.Run("the hand-counted fixture", func(t *testing.T) {
		got, err := store.FeedbackGroups(ctx, fixtureTenant, fixtureSince, 100)
		if err != nil {
			t.Fatal(err)
		}
		sameGroups(t, got, wantFixture())
	})
	t.Run("since is inclusive and later rows drop out", func(t *testing.T) {
		got, err := store.FeedbackGroups(ctx, fixtureTenant, fixtureSince.Add(time.Minute), 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range got {
			if g.EventType == "task.assigned" && labelText(g.Label) == "ui" && g.Snoozed != 0 {
				t.Fatalf("fx-11 (at since) counted after since moved: %+v", g)
			}
		}
		none, err := store.FeedbackGroups(ctx, fixtureTenant, fixtureSince.Add(24*time.Hour), 100)
		if err != nil || len(none) != 0 {
			t.Fatalf("far future since = %+v, %v", none, err)
		}
	})
	t.Run("before since is excluded with its feedback", func(t *testing.T) {
		got, err := store.FeedbackGroups(ctx, fixtureTenant, fixtureSince.Add(-2*time.Hour), 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range got {
			if g.EventType == "task.assigned" && labelText(g.Label) == "backend" && (g.Delivered != 3 || g.Acted != 3) {
				t.Fatalf("with fx-10 the backend row = %+v, want delivered 3 acted 3", g)
			}
		}
	})
	t.Run("another tenant sees only its own rows", func(t *testing.T) {
		got, err := store.FeedbackGroups(ctx, otherTenant, fixtureSince, 100)
		if err != nil {
			t.Fatal(err)
		}
		sameGroups(t, got, []FeedbackGroup{{EventType: "task.assigned", Label: str("backend"), Delivered: 1, Acted: 1, Users: 1}})
	})
	t.Run("an empty tenant has no groups", func(t *testing.T) {
		got, err := store.FeedbackGroups(ctx, "fbk-nobody", fixtureSince, 100)
		if err != nil || len(got) != 0 {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	t.Run("the console is never counted", func(t *testing.T) {
		got, err := store.FeedbackGroups(ctx, "default", fixtureSince, 100)
		if err != nil || len(got) != 0 {
			t.Fatalf("default tenant = %+v, %v", got, err)
		}
	})
	t.Run("the limit keeps the first rows in order", func(t *testing.T) {
		got, err := store.FeedbackGroups(ctx, fixtureTenant, fixtureSince, 2)
		if err != nil {
			t.Fatal(err)
		}
		sameGroups(t, got, wantFixture()[:2])
	})
	t.Run("reading changes no decision", func(t *testing.T) {
		before := decisions(t, events, fixtureTenant)
		if _, err := store.FeedbackGroups(ctx, fixtureTenant, fixtureSince, 100); err != nil {
			t.Fatal(err)
		}
		if after := decisions(t, events, fixtureTenant); after != before {
			t.Fatalf("decisions changed:\n%s\n%s", before, after)
		}
		if before == "" {
			t.Fatal("no decisions read")
		}
	})
}

// decisions renders the class and status of the tenant's critical fixture event, through the
// repository's own tenant lookup.
func decisions(t *testing.T, events event.Repository, tenantID string) string {
	t.Helper()
	reader, ok := events.(event.TenantDecisionReader)
	if !ok {
		t.Fatal("repository has no tenant decision reader")
	}
	out := ""
	for _, id := range []string{"fx-1", "fx-9", "fx-3"} {
		d, found, err := reader.TenantDecision(context.Background(), tenantID, id)
		if err != nil || !found {
			t.Fatalf("decision %s = %v, %v", id, found, err)
		}
		out += id + ":" + d.AttentionClass + "/" + d.Status + "\n"
	}
	return out
}
