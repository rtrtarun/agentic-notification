//go:build integration

package attention

import (
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresScheduleStoreContract runs the same checks as the memory store against a real database.
func TestPostgresScheduleStoreContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	dbtest.Clear(t, conn, "digest_schedules")
	scheduleStoreContract(t, NewPostgresScheduleStore(conn))
}

// TestPostgresScheduleStoreIgnoresOtherTenants proves the tenant filter: a row of another tenant is
// never read, claimed, completed or deleted here.
func TestPostgresScheduleStoreIgnoresOtherTenants(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	dbtest.Clear(t, conn, "digest_schedules")
	store := NewPostgresScheduleStore(conn)
	if _, err := conn.ExecContext(ctx, `INSERT INTO digest_schedules (tenant_id, user_id, next_due_at) VALUES ('acme', 'ann', $1)`, sched0); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.Get(ctx, "ann"); ok {
		t.Fatal("get must not read another tenant")
	}
	if got, err := store.Claim(ctx, sched0.Add(time.Hour), time.Minute, 10); err != nil || len(got) != 0 {
		t.Fatalf("claim must not take another tenant: %v %v", got, err)
	}
	if err := store.Put(ctx, "ann", sched0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if e, ok, _ := store.Get(ctx, "ann"); !ok || !e.NextDueAt.Equal(sched0.Add(2*time.Hour)) {
		t.Fatalf("put makes a separate row for the console: %+v %v", e, ok)
	}
	_ = store.Complete(ctx, "ann", sched0.Add(time.Hour), sched0)
	_ = store.Retry(ctx, "ann", sched0.Add(time.Hour))
	_ = store.Delete(ctx, "ann")
	if _, ok, _ := store.Get(ctx, "ann"); ok {
		t.Fatal("delete must remove the console row")
	}
	var due time.Time
	var attempts int
	if err := conn.QueryRowContext(ctx, `SELECT next_due_at, attempts FROM digest_schedules WHERE tenant_id = 'acme' AND user_id = 'ann'`).Scan(&due, &attempts); err != nil {
		t.Fatalf("the other tenant's row must survive: %v", err)
	}
	if !due.Equal(sched0) || attempts != 0 {
		t.Fatalf("the other tenant's row changed: %v %d", due, attempts)
	}
}

// TestTwoRunnersOnOneDatabaseSendEachDigestOnce runs two runners at the same time on one
// PostgreSQL schedule. Each due person gets one digest.
func TestTwoRunnersOnOneDatabaseSendEachDigestOnce(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	dbtest.Clear(t, conn, "digest_schedules")
	shared := NewPostgresScheduleStore(conn)
	a, b := newRig(t, personalEvents()), newRig(t, personalEvents())
	a.runner.schedules, b.runner.schedules = shared, shared
	b.runner.prefs = a.prefs
	for _, user := range []string{"alice", "bob", "cy"} {
		if user != "alice" { // newRig made alice
			if err := a.accounts.CreateUser(ctx, testUser(user)); err != nil {
				t.Fatal(err)
			}
		}
		a.save(t, user, dailyAt("09:00", "email"))
	}
	b.runner.accounts = a.accounts
	a.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC) // the schedules were set the day before
	b.now = a.now
	var wg sync.WaitGroup
	for _, r := range []*PersonalRunner{a.runner, b.runner} {
		wg.Add(1)
		go func(r *PersonalRunner) {
			defer wg.Done()
			if err := r.Tick(ctx); err != nil {
				t.Errorf("tick: %v", err)
			}
		}(r)
	}
	wg.Wait()
	if total := a.sender.count() + b.sender.count(); total != 3 {
		t.Fatalf("digests sent = %d, want 3 (one for each person)", total)
	}
	seen := map[string]int{}
	for _, s := range append(a.sender.sent, b.sender.sent...) {
		seen[s.user]++
	}
	for user, n := range seen {
		if n != 1 {
			t.Errorf("%s got %d digests", user, n)
		}
	}
}
