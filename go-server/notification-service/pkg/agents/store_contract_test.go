package agents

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
	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

	if list, err := s.List(ctx, "default"); err != nil || len(list) != 0 {
		t.Fatalf("empty store: %v, %v", list, err)
	}
	if _, err := s.Get(ctx, "default", "bot"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get of an unknown agent: %v", err)
	}
	if err := s.Delete(ctx, "default", "bot"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete of an unknown agent: %v", err)
	}

	got, created, err := s.Upsert(ctx, "default", "bot", Changes{Owner: text("sam")}, "admin-1", at)
	want := Agent{Name: "bot", Owner: "sam", Status: StatusActive, CreatedBy: "admin-1", CreatedAt: at, UpdatedAt: at}
	if err != nil || !created || got != want {
		t.Fatalf("first upsert = %+v, %v, %v; want %+v", got, created, err, want)
	}

	// A nil field keeps the value, an empty text clears it, and the creator stays.
	later := at.Add(time.Hour)
	got, created, err = s.Upsert(ctx, "default", "bot", Changes{DisplayName: text("Bot"), Owner: text(""), Team: text("ops"), Description: text("d"), Status: text(StatusRetired)}, "admin-2", later)
	want = Agent{Name: "bot", DisplayName: "Bot", Team: "ops", Description: "d", Status: StatusRetired, CreatedBy: "admin-1", CreatedAt: at, UpdatedAt: later}
	if err != nil || created || got != want {
		t.Fatalf("second upsert = %+v, %v, %v; want %+v", got, created, err, want)
	}
	got, _, err = s.Upsert(ctx, "default", "bot", Changes{}, "admin-2", later)
	if err != nil || got != want {
		t.Fatalf("upsert with no field = %+v, %v; want %+v", got, err, want)
	}
	if got, err = s.Get(ctx, "default", "bot"); err != nil || got != want {
		t.Fatalf("get = %+v, %v; want %+v", got, err, want)
	}

	// Another tenant has its own agent with the same name, and sees nothing else.
	if _, created, err := s.Upsert(ctx, "other", "bot", Changes{Team: text("theirs")}, "x", at); err != nil || !created {
		t.Fatalf("other tenant upsert: %v, %v", created, err)
	}
	if got, _ := s.Get(ctx, "default", "bot"); got != want {
		t.Fatalf("the other tenant changed this agent: %+v", got)
	}
	for _, name := range []string{"alpha", "Zed"} {
		if _, _, err := s.Upsert(ctx, "default", name, Changes{}, "x", at); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.List(ctx, "default")
	if err != nil || len(list) != 3 || list[0].Name != "Zed" || list[1].Name != "alpha" || list[2].Name != "bot" || list[2].Team != "ops" {
		t.Fatalf("list in byte order = %+v, %v", list, err)
	}
	if err := s.Delete(ctx, "default", "bot"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "default", "bot"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete: %v", err)
	}
	if got, err := s.Get(ctx, "other", "bot"); err != nil || got.Team != "theirs" {
		t.Fatalf("delete removed the agent of another tenant: %+v, %v", got, err)
	}
}

func TestMemoryStoreContract(t *testing.T) {
	storeContract(t, NewMemoryStore())
}
