//go:build integration

package db_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

const buildTimeout = 3 * time.Minute

func indexIsValid(t *testing.T, conn *sql.DB, name string) (exists, valid bool) {
	t.Helper()
	err := conn.QueryRow(`SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass($1)`, name).Scan(&valid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false
	}
	if err != nil {
		t.Fatalf("read index %s: %v", name, err)
	}
	return true, valid
}

func execute(t *testing.T, conn *sql.DB, statement string) {
	t.Helper()
	if _, err := conn.Exec(statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

const insertEvent = `INSERT INTO events (id, source, event_type, attention_class) VALUES ($1, 'audit', 'security_alert', 'critical')`

// A failed concurrent build leaves an invalid index under its name. The next build removes it.
func TestBuildIndexesRebuildsAnInvalidIndex(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
	defer cancel()

	execute(t, conn, `DROP INDEX events_source_idx`)
	execute(t, conn, `INSERT INTO events (id, source, event_type) VALUES ('a', 's', 't'), ('b', 's', 't')`)
	// A unique build over two equal sources fails and leaves the index invalid.
	if _, err := conn.Exec(`CREATE UNIQUE INDEX CONCURRENTLY events_source_idx ON events (source)`); err == nil {
		t.Fatal("the unique build over equal rows must fail")
	}
	if exists, valid := indexIsValid(t, conn, "events_source_idx"); !exists || valid {
		t.Fatalf("set-up: exists=%v valid=%v, want an invalid index", exists, valid)
	}

	if err := db.BuildIndexes(ctx, conn); err != nil {
		t.Fatalf("build indexes: %v", err)
	}
	if exists, valid := indexIsValid(t, conn, "events_source_idx"); !exists || !valid {
		t.Errorf("exists=%v valid=%v, want a valid index", exists, valid)
	}
	var unique bool
	if err := conn.QueryRow(`SELECT indisunique FROM pg_index WHERE indexrelid = to_regclass('events_source_idx')`).Scan(&unique); err != nil || unique {
		t.Errorf("unique=%v err=%v, want the index of the schema", unique, err)
	}
}

// Replicas that start together must all finish, also with a pool of one connection.
func TestMigrateAllIsSafeUnderConcurrentStartup(t *testing.T) {
	conn, url := dbtest.OpenIsolatedURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
	defer cancel()
	execute(t, conn, `DROP INDEX events_source_idx, events_held_idx, event_trail_at_idx`)

	const replicas = 4
	var wg sync.WaitGroup
	errs := make(chan error, replicas)
	for i := 0; i < replicas; i++ {
		replica, err := db.Connect(ctx, url, db.PoolConfig{MaxOpenConns: 1})
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { _ = replica.Close() })
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- db.MigrateAll(ctx, replica)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("migrate: %v", err)
		}
	}
	for _, name := range []string{"events_source_idx", "events_held_idx", "event_trail_at_idx"} {
		if exists, valid := indexIsValid(t, conn, name); !exists || !valid {
			t.Errorf("%s: exists=%v valid=%v", name, exists, valid)
		}
	}
}

// The critical path: while an index builds, and while a second replica waits to migrate, a
// critical event can still be written. A second replica that queued its schema statements behind
// the build would block that write.
func TestCriticalWritesContinueDuringAnIndexBuild(t *testing.T) {
	conn, url := dbtest.OpenIsolatedURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
	defer cancel()
	execute(t, conn, `DROP INDEX events_source_idx`)

	// An open write transaction holds the concurrent build in its wait.
	writer, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer writer.Rollback() //nolint:errcheck // no-op after Commit
	if _, err := writer.ExecContext(ctx, insertEvent, "held"); err != nil {
		t.Fatalf("insert: %v", err)
	}

	other, err := db.Connect(ctx, url, db.PoolConfig{MaxOpenConns: 4})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = other.Close() })
	built := make(chan error, 1)
	go func() { built <- db.BuildIndexes(ctx, other) }()
	for building := false; !building; {
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_progress_create_index WHERE datname = current_database())`).Scan(&building); err != nil {
			t.Fatalf("watch the build: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	migrated := make(chan error, 1)
	go func() { migrated <- db.MigrateLocked(ctx, other) }()
	time.Sleep(time.Second)
	select {
	case err := <-migrated:
		t.Fatalf("the second migration must wait for the build, got %v", err)
	default:
	}

	writeCtx, writeCancel := context.WithTimeout(ctx, 5*time.Second)
	defer writeCancel()
	if _, err := conn.ExecContext(writeCtx, insertEvent, "during-build"); err != nil {
		t.Fatalf("a critical event was not written during the build: %v", err)
	}

	if err := writer.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	for _, done := range []chan error{built, migrated} {
		if err := <-done; err != nil {
			t.Errorf("after the writer committed: %v", err)
		}
	}
	if exists, valid := indexIsValid(t, conn, "events_source_idx"); !exists || !valid {
		t.Errorf("exists=%v valid=%v", exists, valid)
	}
}

// A replica that waits for the migration lock must not stay in a transaction while it waits. The
// build of an index waits for the end of each transaction that runs a statement when the build
// takes its snapshots, and the waiting replica waits for the lock that the build holds: a flake
// that ended only when the context ended. Here a holder keeps the lock, a replica waits, and the
// transaction of the replica must stay short while the test watches it.
func TestAReplicaThatWaitsForTheLockKeepsNoTransactionOpen(t *testing.T) {
	conn, url := dbtest.OpenIsolatedURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
	defer cancel()

	holder, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer holder.Rollback() //nolint:errcheck // no-op after Commit
	// 727274 is the key of the migration lock (migrationLockID in package db).
	if _, err := holder.ExecContext(ctx, `SELECT pg_advisory_xact_lock(727274)`); err != nil {
		t.Fatalf("take the lock: %v", err)
	}

	replica, err := db.Connect(ctx, url, db.PoolConfig{MaxOpenConns: 1})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = replica.Close() })
	waitCtx, stopWaiting := context.WithCancel(ctx)
	waited := make(chan error, 1)
	go func() { waited <- db.MigrateLocked(waitCtx, replica) }()
	defer func() {
		stopWaiting()
		<-waited
	}()

	const (
		watchFor   = 3 * time.Second
		oldestOpen = 2 * time.Second
	)
	polls := 0
	for end := time.Now().Add(watchFor); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		var seen int
		var age float64
		err := conn.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(EXTRACT(EPOCH FROM now() - xact_start)), 0)
			FROM pg_stat_activity
			WHERE datname = current_database() AND pid <> pg_backend_pid() AND query LIKE '%pg_try_advisory_xact_lock%'`).Scan(&seen, &age)
		if err != nil {
			t.Fatalf("watch the replica: %v", err)
		}
		polls += seen
		if age > oldestOpen.Seconds() {
			t.Fatalf("the waiting replica kept a transaction open for %.1f s", age)
		}
	}
	if polls == 0 {
		t.Fatal("the replica never tried the lock, so the test watched nothing")
	}
}
