package event

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

type fakeQueryer struct {
	queries []string
	args    [][]any
}

func (f *fakeQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	return nil, nil
}

func (f *fakeQueryer) QueryContext(_ context.Context, query string, args ...any) (*sql.Rows, error) {
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	return nil, nil
}

func (f *fakeQueryer) QueryRow(query string, args ...any) *sql.Row {
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	return nil
}

func TestPostgresRepositorySaveUsesExpectedColumns(t *testing.T) {
	queryer := &fakeQueryer{}
	repo := NewPostgresRepository(queryer)

	err := repo.Save(context.Background(), Event{
		ID:             "evt-1",
		Source:         "github",
		EventType:      "pull_request",
		Repository:     "octo/repo",
		AttentionClass: AttentionCritical,
		DecisionState: &DecisionState{
			Status:      DecisionSent,
			Reason:      "security review",
			MatchedRule: "security-alerts",
		},
		Payload: map[string]interface{}{"foo": "bar"},
	})
	if err != nil {
		t.Fatalf("save event: %v", err)
	}

	if len(queryer.queries) != 1 {
		t.Fatalf("expected 1 query, got %d", len(queryer.queries))
	}
	if len(queryer.args[0]) != 25 {
		t.Fatalf("expected 25 query args, got %d", len(queryer.args[0]))
	}
	if at, ok := queryer.args[0][24].(sql.NullTime); !ok || at.Valid {
		t.Fatalf("an event with no time must leave created_at to the database, got %v", queryer.args[0][24])
	}
	if queryer.args[0][14] != AttentionStateDone {
		t.Fatalf("an event decided at ingest must not be pending, got %v", queryer.args[0][14])
	}
	if queryer.args[0][18] != DefaultTenant {
		t.Fatalf("an empty tenant must be stored as default, got %v", queryer.args[0][18])
	}
	if queryer.args[0][4] != AttentionCritical {
		t.Fatalf("expected attention_class critical, got %v", queryer.args[0][4])
	}
}

func TestInMemoryRepositoryHonoursCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	repo := NewInMemoryRepository()
	if err := repo.Save(ctx, Event{ID: "x"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("save: expected context.Canceled, got %v", err)
	}
	if _, err := allEvents(ctx, repo); !errors.Is(err, context.Canceled) {
		t.Fatalf("list: expected context.Canceled, got %v", err)
	}
}

func TestPostgresRepositorySaveWritesTenantColumns(t *testing.T) {
	queryer := &fakeQueryer{}
	err := NewPostgresRepository(queryer).Save(context.Background(), Event{
		ID: "n-1", TenantID: "acme", RecipientID: "u1", IdempotencyKey: "k1", InApp: true,
		Title: "t", Body: "b", Payload: map[string]interface{}{},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := queryer.args[0]
	if a[18] != "acme" || a[21] != true || a[22] != "t" || a[23] != "b" {
		t.Fatalf("tenant args wrong: %v", a[18:])
	}
	if ns, ok := a[19].(sql.NullString); !ok || ns.String != "u1" || !ns.Valid {
		t.Fatalf("recipient arg wrong: %v", a[19])
	}
	if ns, ok := a[20].(sql.NullString); !ok || ns.String != "k1" || !ns.Valid {
		t.Fatalf("idempotency arg wrong: %v", a[20])
	}
}

func TestPostgresRepositorySaveLeavesRecipientAndKeyNullWhenEmpty(t *testing.T) {
	queryer := &fakeQueryer{}
	if err := NewPostgresRepository(queryer).Save(context.Background(), Event{ID: "e", Payload: map[string]interface{}{}}); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{19, 20} {
		if ns, ok := queryer.args[0][i].(sql.NullString); !ok || ns.Valid {
			t.Fatalf("arg %d must be NULL, got %v", i, queryer.args[0][i])
		}
	}
}

type failingQueryer struct{ fakeQueryer }

func (f *failingQueryer) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, errors.New("boom")
}

func TestPostgresRecipientLookupsWrapQueryErrors(t *testing.T) {
	r := NewPostgresRepository(&failingQueryer{})
	if _, _, err := r.GetForRecipient(context.Background(), "acme", "u1", "x"); err == nil || err.Error() != "get event for recipient: boom" {
		t.Errorf("GetForRecipient error = %v", err)
	}
	if _, _, err := r.LatestForTask(context.Background(), "acme", "u1", "T1"); err == nil || err.Error() != "latest event for task: boom" {
		t.Errorf("LatestForTask error = %v", err)
	}
}

func TestPostgresRepositorySaveWritesCreatedAtTruncatedToMicroseconds(t *testing.T) {
	queryer := &fakeQueryer{}
	at := time.Date(2026, 3, 2, 8, 0, 0, 999999600, time.FixedZone("x", 3600))
	if err := NewPostgresRepository(queryer).Save(context.Background(), Event{ID: "evt-t", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	got, ok := queryer.args[0][24].(sql.NullTime)
	want := time.Date(2026, 3, 2, 7, 0, 0, 999999000, time.UTC)
	if !ok || !got.Valid || !got.Time.Equal(want) || got.Time.Location() != time.UTC {
		t.Fatalf("created_at arg = %+v, want %v", queryer.args[0][24], want)
	}
}
