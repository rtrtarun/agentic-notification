package orgs

import (
	"context"
	"errors"
	"testing"
	"time"
)

func text(s string) *string { return &s }

// storeContract holds every rule that a Store must keep.
func storeContract(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	if list, err := s.ListOrgs(ctx); err != nil || len(list) != 0 {
		t.Fatalf("empty store: %v, %v", list, err)
	}
	if _, err := s.GetOrg(ctx, "org_a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get of an unknown organisation: %v", err)
	}
	if _, err := s.ConsoleTenant(ctx, "org_a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("console tenant of an unknown organisation: %v", err)
	}
	if _, err := s.KeyByHash(ctx, "nothing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown hash: %v", err)
	}

	a := Org{ID: "org_a", Name: "A", Status: StatusActive, Plan: "free", CreatedAt: at}
	b := Org{ID: "org_b", Name: "B", Status: StatusActive, Plan: "free", CreatedAt: at.Add(time.Minute)}
	ta := Tenant{ID: "~a", OrgID: a.ID, ExternalID: ConsoleExternalID, Kind: KindConsole, CreatedAt: at}
	tb := Tenant{ID: "~b", OrgID: b.ID, ExternalID: ConsoleExternalID, Kind: KindConsole, CreatedAt: at}
	if err := s.CreateOrg(ctx, a, ta); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateOrg(ctx, b, tb); err != nil {
		t.Fatal(err)
	}
	// The same id again is refused, and the first organisation does not change.
	if err := s.CreateOrg(ctx, Org{ID: "org_a", Name: "X", Status: StatusActive, Plan: "free", CreatedAt: at}, Tenant{ID: "~x", OrgID: "org_a", ExternalID: "other", Kind: KindConsole, CreatedAt: at}); err == nil {
		t.Fatal("a second organisation with the same id was saved")
	}
	if got, err := s.GetOrg(ctx, "org_a"); err != nil || !got.CreatedAt.Equal(at) || got.Name != "A" {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if _, err := s.GetOrg(ctx, "~x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the refused tenant was saved: %v", err)
	}
	if list, err := s.ListOrgs(ctx); err != nil || len(list) != 2 || list[0].ID != "org_b" || list[1].ID != "org_a" {
		t.Fatalf("list = %+v, %v; want newest first", list, err)
	}
	if got, err := s.ConsoleTenant(ctx, "org_b"); err != nil || got.ID != "~b" || got.OrgID != "org_b" {
		t.Fatalf("console tenant = %+v, %v", got, err)
	}

	got, err := s.UpdateOrg(ctx, "org_a", Changes{Status: text(StatusSuspended)})
	if err != nil || got.Status != StatusSuspended || got.Name != "A" {
		t.Fatalf("update status = %+v, %v", got, err)
	}
	got, err = s.UpdateOrg(ctx, "org_a", Changes{Name: text("A2")})
	if err != nil || got.Status != StatusSuspended || got.Name != "A2" {
		t.Fatalf("update name = %+v, %v", got, err)
	}
	if _, err := s.UpdateOrg(ctx, "org_z", Changes{Name: text("Z")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update of an unknown organisation: %v", err)
	}

	ka := APIKey{ID: "key_a", OrgID: "org_a", Name: "ci", Prefix: "ak_aaaaaaaa", TenantID: "~a", CreatedBy: "op", CreatedAt: at}
	kb := APIKey{ID: "key_b", OrgID: "org_b", Name: "ci", Prefix: "ak_bbbbbbbb", TenantID: "~b", CreatedBy: "op", CreatedAt: at}
	if err := s.CreateKey(ctx, ka, "hash-a"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateKey(ctx, kb, "hash-b"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateKey(ctx, APIKey{ID: "key_c", OrgID: "org_b", Name: "x", Prefix: "ak_cccccccc", TenantID: "~b", CreatedAt: at}, "hash-a"); err == nil {
		t.Fatal("a second key with the same hash was saved")
	}
	k, err := s.KeyByHash(ctx, "hash-b")
	if err != nil || k.ID != "key_b" || k.OrgID != "org_b" || k.TenantID != "~b" || k.RevokedAt != nil || k.LastUsedAt != nil {
		t.Fatalf("key by hash = %+v, %v", k, err)
	}
	if list, err := s.ListKeys(ctx, "org_a"); err != nil || len(list) != 1 || list[0].ID != "key_a" {
		t.Fatalf("keys of org_a = %+v, %v", list, err)
	}
	if list, err := s.ListKeys(ctx, "org_z"); err != nil || len(list) != 0 {
		t.Fatalf("keys of an unknown organisation = %+v, %v", list, err)
	}

	// One organisation cannot revoke the key of another.
	if err := s.RevokeKey(ctx, "org_a", "key_b", at); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke across organisations: %v", err)
	}
	if k, _ := s.KeyByHash(ctx, "hash-b"); k.RevokedAt != nil {
		t.Fatal("the key of org_b was revoked by org_a")
	}
	revoked := at.Add(time.Hour)
	if err := s.RevokeKey(ctx, "org_b", "key_b", revoked); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeKey(ctx, "org_b", "key_b", revoked.Add(time.Hour)); err != nil {
		t.Fatalf("a second revoke: %v", err)
	}
	if k, _ := s.KeyByHash(ctx, "hash-b"); k.RevokedAt == nil || !k.RevokedAt.Equal(revoked) {
		t.Fatalf("revoked at = %v, want %v (the first time)", k.RevokedAt, revoked)
	}

	used := at.Add(2 * time.Hour)
	if err := s.TouchKey(ctx, "key_a", used); err != nil {
		t.Fatal(err)
	}
	if k, _ := s.KeyByHash(ctx, "hash-a"); k.LastUsedAt == nil || !k.LastUsedAt.Equal(used) {
		t.Fatalf("last used = %v, want %v", k.LastUsedAt, used)
	}
}
