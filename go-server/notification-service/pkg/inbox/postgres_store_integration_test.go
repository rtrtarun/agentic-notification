//go:build integration

package inbox

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
)

// postgresFixture empties the database, which must be the test's own: counts read every row.
func postgresFixture(t testing.TB, conn *sql.DB) fixture {
	t.Helper()
	dbtest.Clear(t, conn, "events") // state and trail rows go with their events
	return fixture{
		events: event.NewPostgresRepository(conn),
		state:  NewPostgresRepository(conn),
		store:  NewPostgresStore(conn),
	}
}

func TestPostgresStoreContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	storeContract(t, func(t *testing.T) fixture { return postgresFixture(t, conn) })
}

// seedMany inserts n workspace events a second apart, a third of them read.
func seedMany(b *testing.B, conn *sql.DB, n int) {
	b.Helper()
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO events (id, source, event_type, repository, attention_class, decision_status, decision_reason,
			thread_id, merged_into, created_at)
		 SELECT 'e' || i, 'github', 'pull_request', 'acme/repo' || (i % 50),
			(ARRAY['critical','standard','standard','background'])[1 + i % 4],
			(ARRAY['sent','queued','digest','budget_exceeded','delayed'])[1 + i % 5],
			'reason ' || i, 'thread' || (i % 1000), CASE WHEN i % 20 = 0 THEN 'e' || (i - 1) END,
			TIMESTAMPTZ '2026-01-01' + i * INTERVAL '1 second'
		 FROM generate_series(1, $1::int) i`,
		`INSERT INTO notification_state (event_id, read_at)
		 SELECT id, created_at FROM events WHERE substring(id FROM 2)::int % 3 = 0 AND $1::int > 0`,
		`ANALYZE events`,
		`ANALYZE notification_state`,
	} {
		args := []any{n}
		if stmt[0] == 'A' {
			args = nil
		}
		if _, err := conn.ExecContext(ctx, stmt, args...); err != nil {
			b.Fatal(err)
		}
	}
}

// benchmarkAt runs op against stores of growing size and reports the p95 latency.
func benchmarkAt(b *testing.B, op func(ctx context.Context, f fixture, size int) error) {
	conn := dbtest.OpenIsolated(b)
	for _, size := range []int{1_000, 10_000, 100_000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			f := postgresFixture(b, conn)
			seedMany(b, conn, size)
			var took []time.Duration
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				start := time.Now()
				if err := op(context.Background(), f, size); err != nil {
					b.Fatal(err)
				}
				took = append(took, time.Since(start))
			}
			b.StopTimer()
			slices.Sort(took)
			b.ReportMetric(float64(took[len(took)*95/100].Microseconds())/1000, "p95-ms")
		})
	}
}

func BenchmarkPage(b *testing.B) {
	benchmarkAt(b, func(ctx context.Context, f fixture, _ int) error {
		_, err := f.store.Page(ctx, Query{})
		return err
	})
}

func BenchmarkCounts(b *testing.B) {
	benchmarkAt(b, func(ctx context.Context, f fixture, _ int) error {
		_, err := f.store.Counts(ctx, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
		return err
	})
}

func BenchmarkGet(b *testing.B) {
	benchmarkAt(b, func(ctx context.Context, f fixture, size int) error {
		_, err := f.store.Get(ctx, fmt.Sprintf("e%d", size/2))
		return err
	})
}

func TestPostgresStoreWorkspaceIsolation(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	hosted, err := NewPostgresStore(conn).ForTenant(hostedA)
	if err != nil {
		t.Fatal(err)
	}
	workspaceIsolation(t, workspaceStores{
		events: event.NewPostgresRepository(conn), state: NewPostgresRepository(conn),
		def: NewPostgresStore(conn), hosted: hosted,
	})
}
