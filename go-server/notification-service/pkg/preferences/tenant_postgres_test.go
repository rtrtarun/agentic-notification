package preferences

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

// recordingDB records ExecContext calls; QueryRowContext is never used by these tests
// (Get runs against a real database in the integration test).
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

func TestPostgresTenantPutWritesEmptyColumnsForUnsetValues(t *testing.T) {
	db := &recordingDB{}
	if err := NewPostgresTenantStore(db).Put(context.Background(), "t1", "u1", TenantPreferences{}); err != nil {
		t.Fatal(err)
	}
	want := []any{"t1", "u1", "", "", "", "[]"}
	if len(db.args) != len(want) {
		t.Fatalf("args = %v", db.args)
	}
	for i := range want {
		if db.args[i] != want[i] {
			t.Fatalf("arg %d = %v, want %v (all args %v)", i, db.args[i], want[i], db.args)
		}
	}
	if !strings.Contains(db.query, "IS DISTINCT FROM") {
		t.Fatal("an identical write must leave the row untouched")
	}
}

func TestPostgresTenantPutWritesQuietHoursAndMutes(t *testing.T) {
	db := &recordingDB{}
	p := TenantPreferences{QuietHours: quiet("22:00", "07:00", "Asia/Kolkata"), MutedEventTypes: []string{"task.*", "a\"b"}}
	if err := NewPostgresTenantStore(db).Put(context.Background(), "t1", "u1", p); err != nil {
		t.Fatal(err)
	}
	if db.args[2] != "22:00" || db.args[3] != "07:00" || db.args[4] != "Asia/Kolkata" || db.args[5] != `["task.*","a\"b"]` {
		t.Fatalf("args = %v", db.args)
	}
}

func TestPostgresTenantStoreWrapsErrors(t *testing.T) {
	boom := errors.New("connection reset")
	s := NewPostgresTenantStore(&recordingDB{err: boom})
	if err := s.Put(context.Background(), "t1", "u1", TenantPreferences{}); !errors.Is(err, boom) || !strings.Contains(err.Error(), "tenant preferences") {
		t.Errorf("Put = %v", err)
	}
	if err := s.Delete(context.Background(), "t1", "u1"); !errors.Is(err, boom) || !strings.Contains(err.Error(), "tenant preferences") {
		t.Errorf("Delete = %v", err)
	}
	ok := &recordingDB{}
	if err := NewPostgresTenantStore(ok).Delete(context.Background(), "t1", "u1"); err != nil || ok.args[0] != "t1" || ok.args[1] != "u1" {
		t.Errorf("Delete = %v args %v", err, ok.args)
	}
}

func TestMemoryTenantStoreChangedQuietHoursIsAChange(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryTenantStore()
	tick := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	m.now = func() time.Time { tick = tick.Add(time.Minute); return tick }
	if err := m.Put(ctx, "t1", "u1", TenantPreferences{QuietHours: quiet("22:00", "07:00", "UTC")}); err != nil {
		t.Fatal(err)
	}
	first, _ := m.Get(ctx, "t1", "u1")
	if err := m.Put(ctx, "t1", "u1", TenantPreferences{QuietHours: quiet("22:00", "07:00", "Asia/Kolkata")}); err != nil {
		t.Fatal(err)
	}
	second, _ := m.Get(ctx, "t1", "u1")
	if second.QuietHours.Timezone != "Asia/Kolkata" || !second.UpdatedAt.After(first.UpdatedAt) {
		t.Fatalf("a changed zone must be stored with a new UpdatedAt: %+v then %+v", first, second)
	}
}

func TestTenantServiceDefaultClockIsUTC(t *testing.T) {
	now := NewTenantService(NewMemoryTenantStore()).now()
	if now.Location() != time.UTC || time.Since(now) > time.Minute {
		t.Fatalf("default clock = %v", now)
	}
}
