package feedback

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
)

type fakeResult int64

func (fakeResult) LastInsertId() (int64, error)   { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return int64(r), nil }

type erroringResult struct{ fakeResult }

func (erroringResult) RowsAffected() (int64, error) { return 0, errors.New("no count") }

// recordingDB records ExecContext calls; the queries themselves run in the integration test.
type recordingDB struct {
	query  string
	args   []any
	result sql.Result
	err    error
	qerr   error
}

func (r *recordingDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	r.query, r.args = query, args
	return r.result, r.err
}

func (r *recordingDB) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, r.qerr
}

func TestPostgresAddTenantWritesTenantAndNewColumns(t *testing.T) {
	db := &recordingDB{result: fakeResult(1)}
	added, err := NewPostgresStore(db).AddTenant(context.Background(), "acme", EventFeedback{
		ID: "f-1", EventID: "n-1", UserID: "u1", Action: SignalSnoozed, SnoozeDuration: "2h", TaskID: "T-1",
	})
	if err != nil || !added {
		t.Fatalf("AddTenant = %v, %v", added, err)
	}
	if !strings.Contains(db.query, "ON CONFLICT (id) DO NOTHING") || !strings.Contains(db.query, "tenant_id, snooze_duration, task_id") {
		t.Fatalf("query = %s", db.query)
	}
	if db.args[11] != "acme" || db.args[12] != "2h" || db.args[13] != "T-1" {
		t.Fatalf("args = %v", db.args)
	}
}

func TestPostgresAddTenantReportsARepeatAndWrapsErrors(t *testing.T) {
	added, err := NewPostgresStore(&recordingDB{result: fakeResult(0)}).AddTenant(context.Background(), "acme", EventFeedback{ID: "f-1"})
	if err != nil || added {
		t.Fatalf("repeat = %v, %v", added, err)
	}
	if _, err := NewPostgresStore(&recordingDB{err: errors.New("down")}).AddTenant(context.Background(), "acme", EventFeedback{}); err == nil || !strings.Contains(err.Error(), "insert tenant feedback") {
		t.Fatalf("exec error = %v", err)
	}
	if _, err := NewPostgresStore(&recordingDB{result: erroringResult{}}).AddTenant(context.Background(), "acme", EventFeedback{}); err == nil || !strings.Contains(err.Error(), "count inserted") {
		t.Fatalf("rows affected error = %v", err)
	}
	if _, err := NewPostgresStore(&recordingDB{qerr: errors.New("down")}).ListTenant(context.Background(), "acme", Filter{}); err == nil || !strings.Contains(err.Error(), "list tenant feedback") {
		t.Fatalf("list error = %v", err)
	}
}
