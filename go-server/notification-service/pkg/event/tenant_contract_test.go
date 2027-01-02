package event

import (
	"context"
	"testing"
	"time"
)

// tenantEvent is a tenant event that would be claimable by the worker if the tenant filter failed.
func tenantEvent(id, status string, pending bool) Event {
	return Event{
		ID: id, Source: "taskify", EventType: "task.assigned", AttentionClass: AttentionStandard,
		AttentionPending: pending, TenantID: "acme", RecipientID: "u1", IdempotencyKey: "key-" + id,
		Title: "Assigned", Body: "You have a task", InApp: true,
		DecisionState: &DecisionState{Status: status, Reason: "rule"}, Payload: map[string]any{"taskId": "T1"},
	}
}

// tenantContract is what every repository must do with tenant rows: the console workspace never
// sees them through List, ClaimPending or ListDelayed, while Exists sees every tenant's ids because
// an id is unique across the table. It runs on the memory repository always and on PostgreSQL in
// the integration test.
func tenantContract(t *testing.T, r queueRepo) {
	t.Helper()
	ctx := context.Background()
	now := queueNow

	mine := queued("tc-mine", AttentionStandard, true)
	mineDelayed := queued("tc-mine-delayed", AttentionStandard, false)
	mineDelayed.DecisionState.Status = DecisionDelayed
	for _, e := range []Event{
		mine, mineDelayed,
		tenantEvent("tc-theirs", DecisionQueued, true),
		tenantEvent("tc-theirs-delayed", DecisionDelayed, false),
	} {
		if err := r.Save(ctx, e); err != nil {
			t.Fatalf("save %s: %v", e.ID, err)
		}
	}

	t.Run("List shows only the default workspace", func(t *testing.T) {
		got, err := allEvents(ctx, r)
		if err != nil || idsOf(got) != "tc-mine,tc-mine-delayed" {
			t.Fatalf("List = %q, %v", idsOf(got), err)
		}
	})
	t.Run("ListDelayed shows only the default workspace", func(t *testing.T) {
		got, err := r.ListDelayed(ctx, 10)
		if err != nil || idsOf(got) != "tc-mine-delayed" {
			t.Fatalf("ListDelayed = %q, %v", idsOf(got), err)
		}
	})
	t.Run("ClaimPending never claims a tenant event", func(t *testing.T) {
		got, err := r.ClaimPending(ctx, now, time.Minute, 10)
		if err != nil || idsOf(got) != "tc-mine" {
			t.Fatalf("ClaimPending = %q, %v", idsOf(got), err)
		}
		// Even after a lease expires, the tenant event stays out of the queue.
		got, err = r.ClaimPending(ctx, now.Add(time.Hour), time.Minute, 10)
		if err != nil || idsOf(got) != "tc-mine" {
			t.Fatalf("ClaimPending after lease expiry = %q, %v", idsOf(got), err)
		}
	})
	t.Run("Exists sees every tenant's ids", func(t *testing.T) {
		for _, id := range []string{"tc-mine", "tc-theirs"} {
			if ok, err := r.Exists(ctx, id); err != nil || !ok {
				t.Fatalf("Exists(%s) = %v, %v", id, ok, err)
			}
		}
		if ok, err := r.Exists(ctx, "tc-missing"); err != nil || ok {
			t.Fatalf("Exists(missing) = %v, %v", ok, err)
		}
	})
	t.Run("Save is idempotent on id across tenants", func(t *testing.T) {
		clash := queued("tc-theirs", AttentionStandard, false) // same id, default tenant
		if err := r.Save(ctx, clash); err != nil {
			t.Fatal(err)
		}
		got, _ := allEvents(ctx, r)
		if idsOf(got) != "tc-mine,tc-mine-delayed" {
			t.Fatalf("a second save under a tenant's id leaked into the console: %q", idsOf(got))
		}
	})
	t.Run("TenantDecision answers only for the owning tenant", func(t *testing.T) {
		reader, ok := r.(TenantDecisionReader)
		if !ok {
			t.Fatal("repository does not implement TenantDecisionReader")
		}
		got, found, err := reader.TenantDecision(ctx, "acme", "tc-theirs-delayed")
		if err != nil || !found || got.AttentionClass != AttentionStandard || got.Status != DecisionDelayed {
			t.Fatalf("TenantDecision = %+v, %v, %v", got, found, err)
		}
		for _, c := range [][2]string{{"other", "tc-theirs"}, {"default", "tc-theirs"}, {"acme", "tc-mine"}, {"acme", "tc-missing"}} {
			if _, found, err := reader.TenantDecision(ctx, c[0], c[1]); err != nil || found {
				t.Fatalf("TenantDecision(%s, %s) = %v, %v; want not found", c[0], c[1], found, err)
			}
		}
	})
}

func TestMemoryTenantContract(t *testing.T) { tenantContract(t, NewInMemoryRepository()) }

func TestIsDefaultTenant(t *testing.T) {
	for tenant, want := range map[string]bool{"": true, DefaultTenant: true, "acme": false, "Default": false} {
		if got := (Event{TenantID: tenant}).IsDefaultTenant(); got != want {
			t.Errorf("IsDefaultTenant(%q) = %v, want %v", tenant, got, want)
		}
	}
}
