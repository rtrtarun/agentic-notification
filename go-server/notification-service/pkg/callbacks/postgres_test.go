package callbacks

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
)

type recordingDB struct {
	query string
	args  []any
	err   error
}

func (r *recordingDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	r.query, r.args = query, args
	return nil, r.err
}

func (r *recordingDB) QueryRowContext(context.Context, string, ...any) *sql.Row { return nil }

func TestPostgresPutLeavesAnIdenticalURLUntouched(t *testing.T) {
	db := &recordingDB{}
	if err := NewPostgresStore(db).Put(context.Background(), "t1", "https://a.example/h"); err != nil {
		t.Fatal(err)
	}
	if len(db.args) != 2 || db.args[0] != "t1" || db.args[1] != "https://a.example/h" {
		t.Fatalf("args = %v", db.args)
	}
	if !strings.Contains(db.query, "IS DISTINCT FROM") || !strings.Contains(db.query, "ON CONFLICT (tenant_id)") {
		t.Fatalf("query = %s", db.query)
	}
}

func TestPostgresStoreWrapsErrors(t *testing.T) {
	boom := errors.New("connection reset")
	s := NewPostgresStore(&recordingDB{err: boom})
	if err := s.Put(context.Background(), "t", "u"); !errors.Is(err, boom) || !strings.Contains(err.Error(), "tenant callback") {
		t.Fatalf("Put = %v", err)
	}
	if err := s.Delete(context.Background(), "t"); !errors.Is(err, boom) || !strings.Contains(err.Error(), "tenant callback") {
		t.Fatalf("Delete = %v", err)
	}
}
