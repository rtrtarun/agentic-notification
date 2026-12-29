//go:build integration

package db_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// envLockTimeRows turns TestMigrationLockTime on: a comma-separated list of row counts.
const envLockTimeRows = "MIGRATION_LOCK_ROWS"

const (
	lockTimeLimit = 2 * time.Hour
	writeInterval = 20 * time.Millisecond
)

const seedEvents = `INSERT INTO events (id, source, event_type, repository, attention_class, decision_status,
		payload, tenant_id, recipient_id, trace_id, merged_into, created_at)
	SELECT 'seed-' || g, 'source-' || (g % 20), 'type-' || (g % 50), 'repo-' || (g % 500), 'standard',
		(ARRAY['sent','queued','digest','delayed'])[1 + g % 4], jsonb_build_object('taskId', g % 100000),
		'default', CASE WHEN g % 3 = 0 THEN 'user-' || (g % 1000) END,
		CASE WHEN g % 5 = 0 THEN 'trace-' || (g / 50) END, CASE WHEN g % 7 = 0 THEN 'seed-' || (g - 1) END,
		NOW() - g * INTERVAL '1 second'
	FROM generate_series($1::bigint, $2::bigint) g`

// deferredIndexes are the indexes of db.BuildIndexes on events and event_trail.
var deferredIndexes = []string{
	"events_tenant_task_idx", "events_tenant_created_id_idx", "events_merged_into_idx", "events_repository_idx",
	"event_trail_at_idx", "events_trace_steps_idx", "events_held_idx", "events_source_idx", "events_agent_idx",
}

// TestMigrationLockTime measures how long a write of a critical event waits while the indexes of
// the large tables are built, first with plain CREATE INDEX in one transaction (the migration
// before milestone 49a) and then with db.BuildIndexes. It is opt-in, because it writes many rows:
//
//	MIGRATION_LOCK_ROWS=1000000,5000000,10000000 TEST_DATABASE_URL=... \
//	  go test -tags integration -run TestMigrationLockTime -timeout 3h -v ./pkg/db
func TestMigrationLockTime(t *testing.T) {
	list := os.Getenv(envLockTimeRows)
	if list == "" {
		t.Skip(envLockTimeRows + " not set")
	}
	for _, text := range strings.Split(list, ",") {
		rows, err := strconv.Atoi(strings.TrimSpace(text))
		if err != nil || rows < 1 {
			t.Fatalf("%s: %q is not a row count", envLockTimeRows, text)
		}
		t.Run(fmt.Sprintf("rows=%d", rows), func(t *testing.T) { measureLockTime(t, rows) })
	}
}

func measureLockTime(t *testing.T, rows int) {
	conn := dbtest.OpenIsolated(t)
	ctx, cancel := context.WithTimeout(context.Background(), lockTimeLimit)
	defer cancel()
	drop := `DROP INDEX ` + strings.Join(deferredIndexes, ", ")
	execute(t, conn, drop)
	if _, err := conn.ExecContext(ctx, seedEvents, 1, rows); err != nil {
		t.Fatalf("seed %d rows: %v", rows, err)
	}
	execute(t, conn, `ANALYZE events`)

	// Build once to learn the real definitions, then use them without CONCURRENTLY.
	if err := db.BuildIndexes(ctx, conn); err != nil {
		t.Fatalf("build indexes: %v", err)
	}
	definitions := indexDefinitions(t, conn)
	execute(t, conn, drop)

	took, waited := writesDuring(ctx, t, conn, "plain", func() error {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback() //nolint:errcheck // no-op after Commit
		for _, definition := range definitions {
			if _, err := tx.ExecContext(ctx, definition); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
	t.Logf("%d rows, plain CREATE INDEX in one transaction: build %v, longest write wait %v", rows, took, waited)

	execute(t, conn, drop)
	took, waited = writesDuring(ctx, t, conn, "concurrent", func() error { return db.BuildIndexes(ctx, conn) })
	t.Logf("%d rows, CREATE INDEX CONCURRENTLY: build %v, longest write wait %v", rows, took, waited)
}

func indexDefinitions(t *testing.T, conn *sql.DB) []string {
	t.Helper()
	var definitions []string
	for _, name := range deferredIndexes {
		var definition string
		if err := conn.QueryRow(`SELECT pg_get_indexdef(to_regclass($1))`, name).Scan(&definition); err != nil {
			t.Fatalf("read the definition of %s: %v", name, err)
		}
		definitions = append(definitions, definition)
	}
	return definitions
}

// writesDuring writes critical events, one at a time, while build runs. It returns the time of
// the build and the longest time of one write.
func writesDuring(ctx context.Context, t *testing.T, conn *sql.DB, prefix string, build func() error) (took, longest time.Duration) {
	t.Helper()
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- build() }()
	for i := 0; ; i++ {
		before := time.Now()
		if _, err := conn.ExecContext(ctx, insertEvent, fmt.Sprintf("%s-%d", prefix, i)); err != nil {
			t.Fatalf("write during the build: %v", err)
		}
		if wait := time.Since(before); wait > longest {
			longest = wait
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			return time.Since(start).Round(time.Millisecond), longest.Round(time.Millisecond)
		case <-time.After(writeInterval):
		}
	}
}
