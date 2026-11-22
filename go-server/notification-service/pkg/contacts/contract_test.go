package contacts

import (
	"context"
	"errors"
	"testing"
)

// storeContract is the behaviour every Store must have; the PostgreSQL run is in
// postgres_integration_test.go.
func storeContract(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	svc := NewService(store)

	if _, err := svc.Get(ctx, "t1", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty store Get = %v, want ErrNotFound", err)
	}

	full := Contact{Email: "asha@example.com", SlackUserID: "U0123ABCD", Phone: "+919876543210"}
	if err := svc.Replace(ctx, "t1", "u1", full); err != nil {
		t.Fatalf("replace: %v", err)
	}
	got, err := svc.Get(ctx, "t1", "u1")
	if err != nil || got.Email != full.Email || got.SlackUserID != full.SlackUserID || got.Phone != full.Phone {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	first := got.UpdatedAt
	if first.IsZero() {
		t.Fatal("UpdatedAt must be set")
	}

	// A repeated PUT is a no-op (outbox retries are safe).
	if err := svc.Replace(ctx, "t1", "u1", full); err != nil {
		t.Fatalf("repeat: %v", err)
	}
	if again, _ := svc.Get(ctx, "t1", "u1"); !again.UpdatedAt.Equal(first) {
		t.Fatalf("a repeated identical PUT must not change UpdatedAt: %v vs %v", first, again.UpdatedAt)
	}

	// PUT replaces the whole contact: missing fields are cleared.
	if err := svc.Replace(ctx, "t1", "u1", Contact{Email: "new@example.com"}); err != nil {
		t.Fatalf("replace partial: %v", err)
	}
	got, _ = svc.Get(ctx, "t1", "u1")
	if got.Email != "new@example.com" || got.SlackUserID != "" || got.Phone != "" {
		t.Fatalf("fields must be cleared, got %+v", got)
	}

	// Two tenants never see each other's people, even with the same user id.
	if _, err := svc.Get(ctx, "t2", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tenant t2 must not read t1's contact, got %v", err)
	}
	if err := svc.Replace(ctx, "t2", "u1", Contact{Phone: "+14155550100"}); err != nil {
		t.Fatalf("t2 replace: %v", err)
	}
	if got, _ := svc.Get(ctx, "t1", "u1"); got.Phone != "" {
		t.Fatalf("t2's write leaked into t1: %+v", got)
	}
	if err := svc.Delete(ctx, "t2", "u1"); err != nil {
		t.Fatalf("t2 delete: %v", err)
	}
	if _, err := svc.Get(ctx, "t1", "u1"); err != nil {
		t.Fatalf("deleting t2's contact must keep t1's: %v", err)
	}

	// All-empty deletes; deleting a missing contact is fine.
	if err := svc.Replace(ctx, "t1", "u1", Contact{}); err != nil {
		t.Fatalf("empty replace: %v", err)
	}
	if _, err := svc.Get(ctx, "t1", "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an all-empty contact must delete, Get = %v", err)
	}
	if err := svc.Delete(ctx, "t1", "u1"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
}
