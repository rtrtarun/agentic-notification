package event

import (
	"context"
	"testing"
	"time"
)

type recipientRepo interface {
	Repository
	GetForRecipient(ctx context.Context, tenantID, userID, id string) (Event, bool, error)
	LatestForTask(ctx context.Context, tenantID, userID, taskID string) (Event, bool, error)
}

func taskEvent(id, tenantID, userID string, taskID any, at time.Time) Event {
	return Event{
		ID: id, Source: "taskify", EventType: "task.assigned", AttentionClass: AttentionStandard,
		TenantID: tenantID, RecipientID: userID, CreatedAt: at, Title: "Title " + id, Body: "Body " + id,
		DecisionState: &DecisionState{Status: DecisionSent, Reason: "rule"}, Payload: map[string]any{"taskId": taskID},
	}
}

// recipientContract is what every repository must do for the feedback lookups: tenant and
// recipient scope every answer, a task id matches only as a JSON string, the newest event wins
// and ties go to the higher id. It runs on the memory repository always and on PostgreSQL in
// the integration test.
func recipientContract(t *testing.T, r recipientRepo) {
	t.Helper()
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for _, e := range []Event{
		taskEvent("rc-old", "acme", "u1", "T1", base),
		taskEvent("rc-new", "acme", "u1", "T1", base.Add(time.Minute)),
		taskEvent("rc-tie-a", "acme", "u1", "T2", base),
		taskEvent("rc-tie-b", "acme", "u1", "T2", base),
		taskEvent("rc-number", "acme", "u1", 7, base),
		taskEvent("rc-other-user", "acme", "u2", "T1", base.Add(time.Hour)),
		taskEvent("rc-other-tenant", "globex", "u1", "T1", base.Add(time.Hour)),
		{ID: "rc-workspace", Source: "github", EventType: "push", AttentionClass: AttentionStandard, CreatedAt: base.Add(time.Hour), Payload: map[string]any{"taskId": "T1"}},
	} {
		if err := r.Save(ctx, e); err != nil {
			t.Fatalf("save %s: %v", e.ID, err)
		}
	}

	t.Run("GetForRecipient is scoped by tenant and person", func(t *testing.T) {
		got, ok, err := r.GetForRecipient(ctx, "acme", "u1", "rc-new")
		if err != nil || !ok || got.ID != "rc-new" || got.Source != "taskify" || got.EventType != "task.assigned" {
			t.Fatalf("own event = %+v %v %v", got, ok, err)
		}
		if got.Title != "Title rc-new" || got.Body != "Body rc-new" || got.TenantID != "acme" || got.RecipientID != "u1" {
			t.Fatalf("the tenant fields are missing: title %q body %q tenant %q recipient %q", got.Title, got.Body, got.TenantID, got.RecipientID)
		}
		for name, c := range map[string][3]string{
			"another person":   {"acme", "u2", "rc-new"},
			"another tenant":   {"globex", "u1", "rc-new"},
			"unknown id":       {"acme", "u1", "rc-missing"},
			"workspace event":  {"default", "", "rc-workspace"},
			"workspace tenant": {"default", "u1", "rc-workspace"},
		} {
			if _, ok, err := r.GetForRecipient(ctx, c[0], c[1], c[2]); err != nil || ok {
				t.Errorf("%s: found = %v, err = %v; want not found", name, ok, err)
			}
		}
	})

	// An action token's expiry is CreatedAt + 7 days in Unix seconds, so both stores must keep the
	// same instant: truncated to microseconds, never rounded (PostgreSQL rounds on its own).
	t.Run("CreatedAt is kept as the same microsecond in every store", func(t *testing.T) {
		for name, at := range map[string]time.Time{
			"nanoseconds":      time.Date(2026, 3, 2, 8, 0, 0, 123456789, time.UTC),
			"rounds up in sql": time.Date(2026, 3, 2, 8, 0, 0, 999999600, time.UTC),
			"not utc":          time.Date(2026, 3, 2, 8, 0, 0, 500000700, time.FixedZone("x", 5*3600)),
		} {
			id := "rc-time-" + name
			if err := r.Save(ctx, taskEvent(id, "acme", "u1", "T-time", at)); err != nil {
				t.Fatalf("save: %v", err)
			}
			got, ok, err := r.GetForRecipient(ctx, "acme", "u1", id)
			if err != nil || !ok {
				t.Fatalf("%s: get = %v %v", name, ok, err)
			}
			want := at.UTC().Truncate(time.Microsecond)
			if !got.CreatedAt.Equal(want) || got.CreatedAt.Add(7*24*time.Hour).Unix() != want.Add(7*24*time.Hour).Unix() {
				t.Errorf("%s: stored %v, want %v", name, got.CreatedAt, want)
			}
		}
	})

	t.Run("LatestForTask picks the newest event of the person", func(t *testing.T) {
		got, ok, err := r.LatestForTask(ctx, "acme", "u1", "T1")
		if err != nil || !ok || got.ID != "rc-new" {
			t.Fatalf("latest = %q %v %v, want rc-new", got.ID, ok, err)
		}
		got, ok, _ = r.LatestForTask(ctx, "acme", "u2", "T1")
		if !ok || got.ID != "rc-other-user" {
			t.Fatalf("u2 latest = %q %v", got.ID, ok)
		}
		got, ok, _ = r.LatestForTask(ctx, "globex", "u1", "T1")
		if !ok || got.ID != "rc-other-tenant" {
			t.Fatalf("globex latest = %q %v", got.ID, ok)
		}
	})

	t.Run("ties go to the higher id", func(t *testing.T) {
		got, ok, err := r.LatestForTask(ctx, "acme", "u1", "T2")
		if err != nil || !ok || got.ID != "rc-tie-b" {
			t.Fatalf("tie = %q %v %v, want rc-tie-b", got.ID, ok, err)
		}
	})

	t.Run("a numeric taskId never matches its text form", func(t *testing.T) {
		if got, ok, err := r.LatestForTask(ctx, "acme", "u1", "7"); err != nil || ok {
			t.Fatalf("number matched as text: %q %v %v", got.ID, ok, err)
		}
	})

	t.Run("no match and the workspace never match", func(t *testing.T) {
		for name, c := range map[string][3]string{
			"unknown task":    {"acme", "u1", "T9"},
			"unknown person":  {"acme", "u9", "T1"},
			"default tenant":  {"default", "", "T1"},
			"default, a user": {"default", "u1", "T1"},
		} {
			if _, ok, err := r.LatestForTask(ctx, c[0], c[1], c[2]); err != nil || ok {
				t.Errorf("%s: found = %v, err = %v", name, ok, err)
			}
		}
	})
}

func TestInMemoryRecipientContract(t *testing.T) { recipientContract(t, NewInMemoryRepository()) }

func TestInMemoryRecipientLookupsHonourCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := NewInMemoryRepository()
	if _, _, err := r.GetForRecipient(ctx, "acme", "u1", "x"); err == nil {
		t.Error("GetForRecipient ignored a cancelled context")
	}
	if _, _, err := r.LatestForTask(ctx, "acme", "u1", "x"); err == nil {
		t.Error("LatestForTask ignored a cancelled context")
	}
}
