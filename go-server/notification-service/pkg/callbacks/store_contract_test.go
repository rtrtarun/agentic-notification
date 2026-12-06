package callbacks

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

	if _, err := store.Get(ctx, "t1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty store Get = %v, want ErrNotFound", err)
	}
	if err := store.Put(ctx, "t1", "https://a.example/hook"); err != nil {
		t.Fatalf("put: %v", err)
	}
	first, err := store.Get(ctx, "t1")
	if err != nil || first.URL != "https://a.example/hook" || first.UpdatedAt.IsZero() {
		t.Fatalf("Get = %+v, %v", first, err)
	}

	// An identical repeat leaves updatedAt alone.
	if err := store.Put(ctx, "t1", "https://a.example/hook"); err != nil {
		t.Fatalf("repeat: %v", err)
	}
	if again, _ := store.Get(ctx, "t1"); !again.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatalf("an identical repeat moved updatedAt: %v then %v", first.UpdatedAt, again.UpdatedAt)
	}

	// A different URL replaces it.
	if err := store.Put(ctx, "t1", "https://a.example/other"); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if got, _ := store.Get(ctx, "t1"); got.URL != "https://a.example/other" {
		t.Fatalf("replace kept %q", got.URL)
	}

	// Two tenants never see each other's URL.
	if _, err := store.Get(ctx, "t2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("t2 must not read t1's url, got %v", err)
	}
	if err := store.Put(ctx, "t2", "https://b.example/hook"); err != nil {
		t.Fatalf("t2 put: %v", err)
	}
	if got, _ := store.Get(ctx, "t1"); got.URL != "https://a.example/other" {
		t.Fatalf("t2's write leaked into t1: %+v", got)
	}
	if err := store.Delete(ctx, "t2"); err != nil {
		t.Fatalf("t2 delete: %v", err)
	}
	if _, err := store.Get(ctx, "t1"); err != nil {
		t.Fatalf("deleting t2's url must keep t1's: %v", err)
	}

	// Delete removes; deleting again is fine.
	if err := store.Delete(ctx, "t1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.Get(ctx, "t1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after delete = %v", err)
	}
	if err := store.Delete(ctx, "t1"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
}
