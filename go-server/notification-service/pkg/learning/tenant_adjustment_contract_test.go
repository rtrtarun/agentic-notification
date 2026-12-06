package learning

import (
	"context"
	"errors"
	"testing"
	"time"
)

// tenantAdjustmentContract is the behaviour every TenantAdjustmentRepository (and the console
// AdjustmentRepository beside it) must have: app rows are keyed by tenant, the console never sees
// them, a console row and an app row for the same source and event type live side by side, and the
// app's claimed evidence and the decider round-trip. It runs on the memory repository always and
// on PostgreSQL in the integration test, on a database of its own because ListActiveApp reads every
// tenant.
func tenantAdjustmentContract(t *testing.T, r interface {
	AdjustmentRepository
	TenantAdjustmentRepository
}) {
	t.Helper()
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	decided := base.Add(3 * time.Hour)

	consoleID := AdjustmentID("taskify", "task.assigned", "")
	if err := r.Save(ctx, Adjustment{ID: consoleID, Source: "taskify", EventType: "task.assigned", Delta: -5, Status: AdjustmentActive, Version: 7, CreatedAt: base, UpdatedAt: base}); err != nil {
		t.Fatal(err)
	}
	acme := TenantAdjustmentID("acme", "taskify", "task.assigned")
	acme2 := TenantAdjustmentID("acme", "taskify", "task.commented")
	globex := TenantAdjustmentID("globex", "taskify", "task.assigned")
	for _, a := range []Adjustment{
		{ID: acme, TenantID: "acme", Source: "taskify", EventType: "task.assigned", Delta: -12, Status: AdjustmentActive, Version: 2, ResolvedBy: "Asha", ResolvedAt: &decided,
			ClaimedEvidence: ClaimedEvidence{SignalCount: 40, Rationale: "people dismiss these"}, CreatedAt: base, UpdatedAt: base.Add(time.Hour)},
		{ID: acme2, TenantID: "acme", Source: "taskify", EventType: "task.commented", Delta: 6, Status: AdjustmentProposed, CreatedAt: base, UpdatedAt: base.Add(2 * time.Hour)},
		{ID: globex, TenantID: "globex", Source: "taskify", EventType: "task.assigned", Delta: 9, Status: AdjustmentActive, Version: 11, CreatedAt: base, UpdatedAt: base},
	} {
		if err := r.SaveTenant(ctx, a); err != nil {
			t.Fatalf("SaveTenant %s: %v", a.ID, err)
		}
	}

	t.Run("a console row and app rows for the same source and event type live side by side", func(t *testing.T) {
		if got, err := r.Get(ctx, consoleID); err != nil || got.Delta != -5 || got.TenantID != "" {
			t.Fatalf("console row = %+v %v", got, err)
		}
		got, err := r.GetTenant(ctx, "acme", acme)
		if err != nil || got.Delta != -12 || got.TenantID != "acme" || got.Origin != OriginApp {
			t.Fatalf("app row = %+v %v", got, err)
		}
	})

	t.Run("the console reads never return an app row", func(t *testing.T) {
		list, err := r.List(ctx, "")
		if err != nil || len(list) != 1 || list[0].ID != consoleID {
			t.Fatalf("console list = %+v %v", list, err)
		}
		if active, _ := r.List(ctx, AdjustmentActive); len(active) != 1 || active[0].ID != consoleID {
			t.Fatalf("console active list = %+v", active)
		}
		for _, id := range []string{acme, acme2, globex} {
			if _, err := r.Get(ctx, id); !errors.Is(err, ErrAdjustmentNotFound) {
				t.Fatalf("console Get(%s) = %v, want not found", id, err)
			}
		}
		if v, err := r.MaxVersion(ctx); err != nil || v != 7 {
			t.Fatalf("console MaxVersion = %d %v, want 7 (app versions 2 and 11 never count)", v, err)
		}
	})

	t.Run("a tenant reads only its own rows", func(t *testing.T) {
		if _, err := r.GetTenant(ctx, "globex", acme); !errors.Is(err, ErrAdjustmentNotFound) {
			t.Fatalf("another tenant's id = %v, want not found", err)
		}
		if _, err := r.GetTenant(ctx, "acme", consoleID); !errors.Is(err, ErrAdjustmentNotFound) {
			t.Fatalf("a console id = %v, want not found", err)
		}
		if _, err := r.GetTenant(ctx, "default", consoleID); !errors.Is(err, ErrAdjustmentNotFound) {
			t.Fatalf("the default tenant = %v, want not found", err)
		}
		if _, err := r.GetTenant(ctx, "", consoleID); !errors.Is(err, ErrAdjustmentNotFound) {
			t.Fatalf("no tenant = %v, want not found", err)
		}
		list, err := r.ListTenant(ctx, "acme", "")
		if err != nil || len(list) != 2 || list[0].ID != acme2 || list[1].ID != acme {
			t.Fatalf("acme list = %+v %v, want newest update first", list, err)
		}
		if only, _ := r.ListTenant(ctx, "acme", AdjustmentActive); len(only) != 1 || only[0].ID != acme {
			t.Fatalf("acme active = %+v", only)
		}
		if none, _ := r.ListTenant(ctx, "default", ""); len(none) != 0 {
			t.Fatalf("the default tenant lists %+v", none)
		}
		if none, _ := r.ListTenant(ctx, "nobody", ""); len(none) != 0 {
			t.Fatalf("an unknown tenant lists %+v", none)
		}
	})

	t.Run("claimed evidence and the decider round-trip", func(t *testing.T) {
		got, _ := r.GetTenant(ctx, "acme", acme)
		if got.ClaimedEvidence != (ClaimedEvidence{SignalCount: 40, Rationale: "people dismiss these"}) || got.ResolvedBy != "Asha" || got.ResolvedAt == nil || !got.ResolvedAt.Equal(decided) {
			t.Fatalf("round trip = %+v", got)
		}
		if got.Evidence != (TuneEvidence{}) {
			t.Fatalf("the counted evidence column stays empty for an app row: %+v", got.Evidence)
		}
	})

	t.Run("versions are per tenant", func(t *testing.T) {
		if v, _ := r.MaxVersionTenant(ctx, "acme"); v != 2 {
			t.Fatalf("acme = %d", v)
		}
		if v, _ := r.MaxVersionTenant(ctx, "globex"); v != 11 {
			t.Fatalf("globex = %d", v)
		}
		if v, _ := r.MaxVersionTenant(ctx, "default"); v != 0 {
			t.Fatalf("default = %d, want 0", v)
		}
		if v, _ := r.MaxVersionTenant(ctx, "nobody"); v != 0 {
			t.Fatalf("nobody = %d", v)
		}
	})

	t.Run("every tenant's active app rows can be listed, and nothing else", func(t *testing.T) {
		list, err := r.ListActiveApp(ctx)
		if err != nil || len(list) != 2 {
			t.Fatalf("active app = %+v %v", list, err)
		}
		seen := map[string]bool{}
		for _, a := range list {
			seen[a.ID] = a.TenantID != "" && a.Origin == OriginApp && a.Status == AdjustmentActive
		}
		if !seen[acme] || !seen[globex] {
			t.Fatalf("active app = %+v", seen)
		}
	})

	t.Run("saving again replaces the row and never adds one", func(t *testing.T) {
		a, _ := r.GetTenant(ctx, "acme", acme2)
		a.Status, a.Delta, a.Version, a.ResolvedBy, a.UpdatedAt = AdjustmentActive, 8, 3, "Ben", base.Add(5*time.Hour)
		a.ClaimedEvidence = ClaimedEvidence{SignalCount: 3, Rationale: "again"}
		if err := r.SaveTenant(ctx, a); err != nil {
			t.Fatal(err)
		}
		got, _ := r.GetTenant(ctx, "acme", acme2)
		if got.Status != AdjustmentActive || got.Delta != 8 || got.Version != 3 || got.ResolvedBy != "Ben" || got.ClaimedEvidence.Rationale != "again" {
			t.Fatalf("after replace = %+v", got)
		}
		if list, _ := r.ListTenant(ctx, "acme", ""); len(list) != 2 {
			t.Fatalf("rows = %d, want 2", len(list))
		}
	})

	t.Run("SaveTenantIf writes only from the expected status", func(t *testing.T) {
		id := TenantAdjustmentID("acme", "taskify", "task.cas")
		a := Adjustment{ID: id, TenantID: "acme", Source: "taskify", EventType: "task.cas", Delta: 4, Status: AdjustmentProposed, CreatedAt: base, UpdatedAt: base}
		if err := r.SaveTenantIf(ctx, a, ""); err != nil {
			t.Fatalf("insert when absent: %v", err)
		}
		if err := r.SaveTenantIf(ctx, a, ""); !errors.Is(err, ErrWrongState) {
			t.Fatalf("insert over an existing row = %v, want ErrWrongState", err)
		}
		next := a
		next.Status, next.Version = AdjustmentActive, 4
		if err := r.SaveTenantIf(ctx, next, AdjustmentActive); !errors.Is(err, ErrWrongState) {
			t.Fatalf("update from the wrong status = %v, want ErrWrongState", err)
		}
		if got, _ := r.GetTenant(ctx, "acme", id); got.Status != AdjustmentProposed || got.Version != 0 {
			t.Fatalf("a refused write changed the row: %+v", got)
		}
		if err := r.SaveTenantIf(ctx, next, AdjustmentProposed); err != nil {
			t.Fatalf("update from the right status: %v", err)
		}
		if got, _ := r.GetTenant(ctx, "acme", id); got.Status != AdjustmentActive || got.Version != 4 {
			t.Fatalf("after the update: %+v", got)
		}
		missing := next
		missing.ID = TenantAdjustmentID("acme", "taskify", "task.none")
		if err := r.SaveTenantIf(ctx, missing, AdjustmentProposed); !errors.Is(err, ErrWrongState) {
			t.Fatalf("update of a missing row = %v, want ErrWrongState", err)
		}
		other := next
		other.TenantID, other.Delta = "globex", 9
		if err := r.SaveTenantIf(ctx, other, AdjustmentActive); err == nil {
			t.Fatal("another tenant must not overwrite the row")
		}
		if got, _ := r.GetTenant(ctx, "acme", id); got.TenantID != "acme" || got.Delta != 4 {
			t.Fatalf("another tenant changed the row: %+v", got)
		}
	})

	t.Run("an app row needs a tenant", func(t *testing.T) {
		if err := r.SaveTenant(ctx, Adjustment{ID: "ta-x", Source: "taskify", EventType: "x", Delta: 1, Status: AdjustmentProposed, CreatedAt: base, UpdatedAt: base}); err == nil {
			t.Fatal("SaveTenant without a tenant must fail")
		}
	})
}

func TestMemoryTenantAdjustmentsContract(t *testing.T) {
	tenantAdjustmentContract(t, NewMemoryAdjustments())
}
