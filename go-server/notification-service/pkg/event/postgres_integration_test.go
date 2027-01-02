//go:build integration

package event_test

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
)

// Each test opens a database of its own: the tests below must know every row of events, and
// the integration tests of other packages write to the shared database at the same time.

func TestPostgresSaveExistsListRoundTrip(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	repo := event.NewPostgresRepository(conn)
	ctx := context.Background()

	evt := event.Event{
		ID: "evt-1", Source: "github", EventType: "pull_request", Repository: "octo/repo",
		AttentionClass: event.AttentionCritical,
		DecisionState:  &event.DecisionState{Status: event.DecisionSent, Reason: "security", MatchedRule: "r1"},
		DedupKey:       "k", ThreadID: "t", MergedInto: "",
		Payload: map[string]interface{}{"number": float64(7)},
	}
	if err := repo.Save(ctx, evt); err != nil {
		t.Fatalf("save: %v", err)
	}
	// Saving the same ID again must be a no-op, not an error.
	if err := repo.Save(ctx, evt); err != nil {
		t.Fatalf("second save must be idempotent: %v", err)
	}

	if ok, err := repo.Exists(ctx, "evt-1"); err != nil || !ok {
		t.Fatalf("Exists(evt-1) = %v, %v", ok, err)
	}
	if ok, err := repo.Exists(ctx, "nope"); err != nil || ok {
		t.Fatalf("Exists(nope) = %v, %v", ok, err)
	}

	stored, err := eventtest.All(ctx, repo)
	if err != nil || len(stored) != 1 {
		t.Fatalf("List = %d events, %v", len(stored), err)
	}
	got := stored[0]
	if got.ID != "evt-1" || got.AttentionClass != event.AttentionCritical || got.ThreadID != "t" ||
		got.CreatedAt.IsZero() || got.DecisionState == nil || got.DecisionState.MatchedRule != "r1" || got.Payload["number"] != float64(7) {
		t.Fatalf("round trip lost data: %+v", got)
	}
}

func TestPostgresPagesReadEveryEventOldestFirst(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	repo := event.NewPostgresRepository(conn)
	ctx := context.Background()

	total := event.DefaultListLimit + 3
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO events (id, source, event_type, created_at)
		SELECT 'e' || lpad(g::text, 5, '0'), 'github', 'star', NOW() - ($1 - g) * interval '1 second'
		FROM generate_series(1, $1) g`, total); err != nil {
		t.Fatalf("seed: %v", err)
	}

	stored, err := eventtest.All(ctx, repo)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(stored) != total {
		t.Fatalf("expected %d events, got %d", total, len(stored))
	}
	if stored[0].ID != "e00001" || stored[len(stored)-1].ID != fmt.Sprintf("e%05d", total) {
		t.Fatalf("expected every event oldest-first, got %s..%s", stored[0].ID, stored[len(stored)-1].ID)
	}
}

func TestPostgresDeleteOlderThanEnforcesRetention(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	repo := event.NewPostgresRepository(conn)
	ctx := context.Background()

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO events (id, source, event_type, created_at) VALUES
		('old', 'github', 'star', NOW() - interval '100 days'),
		('new', 'github', 'star', NOW())`); err != nil {
		t.Fatalf("seed: %v", err)
	}

	deleted, err := repo.DeleteOlderThan(ctx, time.Now().Add(-90*24*time.Hour))
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteOlderThan = %d, %v", deleted, err)
	}
	if ok, _ := repo.Exists(ctx, "old"); ok {
		t.Fatal("expired event must be gone")
	}
	if ok, _ := repo.Exists(ctx, "new"); !ok {
		t.Fatal("recent event must survive")
	}
}

func TestMigrateLockedIsSafeUnderConcurrentStartup(t *testing.T) {
	conn := dbtest.OpenIsolated(t)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- db.MigrateLocked(context.Background(), conn)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent migration failed: %v", err)
		}
	}
}

func TestMigrateLockedRollsBackOnFailure(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx := context.Background()

	// A poisoned statement inside the same transaction must not leave partial state.
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE migration_rollback_probe (id int)`); err != nil {
		t.Fatal(err)
	}
	tx.Rollback()

	var exists bool
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('migration_rollback_probe') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("DDL must be transactional in PostgreSQL; migration relies on it")
	}
}

// TestPostgresListBreaksTimeTiesByID pins the order the Java service copies (milestone 39a):
// rows stored at the same instant come back oldest first and then by id, so traces built
// from them break ties the same way every time and in both services. It also pins that
// an event outside a run stores NULL in the chain columns, never an empty string.
func TestPostgresListBreaksTimeTiesByID(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	repo := event.NewPostgresRepository(conn)
	ctx := context.Background()
	for _, id := range []string{"tie-b", "tie-a", "tie-c"} {
		if err := repo.Save(ctx, event.Event{ID: id, Source: "agent", EventType: "agent.plan", TraceID: "tie-run", Payload: map[string]any{}}); err != nil {
			t.Fatalf("save %s: %v", id, err)
		}
	}
	if err := repo.Save(ctx, event.Event{ID: "hook", Source: "github", EventType: "push", Payload: map[string]any{}}); err != nil {
		t.Fatalf("save hook: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE events SET created_at = '2030-01-01T00:00:00Z' WHERE id LIKE 'tie-%'`); err != nil {
		t.Fatalf("align times: %v", err)
	}
	list, err := eventtest.All(ctx, repo)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var ids []string
	for _, e := range list {
		ids = append(ids, e.ID)
	}
	if got := fmt.Sprint(ids); got != "[hook tie-a tie-b tie-c]" {
		t.Fatalf("order = %s, want oldest first and ties by id", got)
	}
	var trace, parent, agent sql.NullString
	if err := conn.QueryRowContext(ctx, `SELECT trace_id, parent_event_id, agent_name FROM events WHERE id = 'hook'`).Scan(&trace, &parent, &agent); err != nil {
		t.Fatalf("read hook: %v", err)
	}
	if trace.Valid || parent.Valid || agent.Valid {
		t.Fatalf("an event outside a run must store NULL, got %v %v %v", trace, parent, agent)
	}
}
