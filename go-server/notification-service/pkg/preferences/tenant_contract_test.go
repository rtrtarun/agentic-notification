package preferences

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// tenantStoreContract is the behaviour every TenantStore must have. It runs on the memory
// store always and on PostgreSQL in tenant_postgres_integration_test.go.
func tenantStoreContract(t *testing.T, s TenantStore) {
	t.Helper()
	ctx := context.Background()
	svc := NewTenantService(s)

	if _, err := svc.Get(ctx, "t1", "u1"); !errors.Is(err, ErrTenantNotFound) {
		t.Fatalf("empty store Get = %v, want ErrTenantNotFound", err)
	}

	full := TenantPreferences{
		QuietHours:      &TenantQuietHours{Start: "22:00", End: "07:00", Timezone: "Asia/Kolkata"},
		MutedEventTypes: []string{"task.*", "comment.added"},
	}
	if _, err := svc.Replace(ctx, "t1", "u1", full); err != nil {
		t.Fatalf("replace: %v", err)
	}
	got, err := svc.Get(ctx, "t1", "u1")
	if err != nil || got.QuietHours == nil || *got.QuietHours != *full.QuietHours ||
		!reflect.DeepEqual(got.MutedEventTypes, full.MutedEventTypes) {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	first := got.UpdatedAt
	if first.IsZero() {
		t.Fatal("UpdatedAt must be set")
	}

	// A repeated identical PUT changes nothing, not even UpdatedAt.
	if _, err := svc.Replace(ctx, "t1", "u1", full); err != nil {
		t.Fatalf("repeat: %v", err)
	}
	if again, _ := svc.Get(ctx, "t1", "u1"); !again.UpdatedAt.Equal(first) {
		t.Fatalf("a repeated identical PUT must not change UpdatedAt: %v vs %v", first, again.UpdatedAt)
	}

	// Order is kept: the same mutes in another order are a change.
	reordered := TenantPreferences{QuietHours: full.QuietHours, MutedEventTypes: []string{"comment.added", "task.*"}}
	if _, err := svc.Replace(ctx, "t1", "u1", reordered); err != nil {
		t.Fatalf("reorder: %v", err)
	}
	if got, _ := svc.Get(ctx, "t1", "u1"); !reflect.DeepEqual(got.MutedEventTypes, reordered.MutedEventTypes) {
		t.Fatalf("mutes must keep their order: %v", got.MutedEventTypes)
	}

	// PUT replaces the whole object: quiet hours left out are cleared, mutes never null.
	if _, err := svc.Replace(ctx, "t1", "u1", TenantPreferences{MutedEventTypes: []string{"task.assigned"}}); err != nil {
		t.Fatalf("replace mutes only: %v", err)
	}
	got, _ = svc.Get(ctx, "t1", "u1")
	if got.QuietHours != nil || !reflect.DeepEqual(got.MutedEventTypes, []string{"task.assigned"}) {
		t.Fatalf("quiet hours must be cleared, got %+v", got)
	}
	quietOnly := TenantPreferences{QuietHours: &TenantQuietHours{Start: "13:00", End: "15:00", Timezone: "UTC"}}
	if _, err := svc.Replace(ctx, "t1", "u1", quietOnly); err != nil {
		t.Fatalf("replace quiet only: %v", err)
	}
	got, _ = svc.Get(ctx, "t1", "u1")
	if got.QuietHours == nil || got.QuietHours.Start != "13:00" || got.MutedEventTypes == nil || len(got.MutedEventTypes) != 0 {
		t.Fatalf("mutes must be cleared to an empty list, got %+v", got)
	}

	// Two tenants never see each other's people, even with the same user id; two people
	// of one tenant are independent too.
	if _, err := svc.Get(ctx, "t2", "u1"); !errors.Is(err, ErrTenantNotFound) {
		t.Fatalf("tenant t2 must not read t1's preferences, got %v", err)
	}
	if _, err := svc.Get(ctx, "t1", "u2"); !errors.Is(err, ErrTenantNotFound) {
		t.Fatalf("u2 must not read u1's preferences, got %v", err)
	}
	if _, err := svc.Replace(ctx, "t2", "u1", TenantPreferences{MutedEventTypes: []string{"*"}}); err != nil {
		t.Fatalf("t2 replace: %v", err)
	}
	if got, _ := svc.Get(ctx, "t1", "u1"); len(got.MutedEventTypes) != 0 || got.QuietHours == nil {
		t.Fatalf("t2's write leaked into t1: %+v", got)
	}
	if err := svc.Delete(ctx, "t2", "u1"); err != nil {
		t.Fatalf("t2 delete: %v", err)
	}
	if _, err := svc.Get(ctx, "t1", "u1"); err != nil {
		t.Fatalf("deleting t2's preferences must keep t1's: %v", err)
	}

	// Nothing set deletes; deleting missing preferences is fine.
	empty, err := svc.Replace(ctx, "t1", "u1", TenantPreferences{})
	if err != nil || !empty.Empty() || empty.MutedEventTypes == nil {
		t.Fatalf("empty replace = %+v, %v", empty, err)
	}
	if _, err := svc.Get(ctx, "t1", "u1"); !errors.Is(err, ErrTenantNotFound) {
		t.Fatalf("nothing set must delete, Get = %v", err)
	}
	if err := svc.Delete(ctx, "t1", "u1"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
}

func TestMemoryTenantStoreContract(t *testing.T) {
	tenantStoreContract(t, NewMemoryTenantStore())
}
