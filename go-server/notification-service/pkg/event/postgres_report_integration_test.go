//go:build integration

package event

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/lib/pq"
)

// TestPostgresReportContract runs on an isolated database, because the reads cover every console
// event in the table.
func TestPostgresReportContract(t *testing.T) {
	reportContract(t, NewPostgresRepository(dbtest.OpenIsolated(t)))
}

// fillReports inserts n console events, one per second: runs of ten steps, one held event in
// every fifty, and two sources.
func fillReports(t testing.TB, conn *sql.DB, n int) {
	t.Helper()
	if _, err := conn.ExecContext(context.Background(), `
		INSERT INTO events (id, source, event_type, attention_class, decision_status, trace_id, created_at)
		SELECT 'e' || lpad(i::text, 7, '0'), CASE WHEN i % 2 = 0 THEN 'github' ELSE 'agent' END, 'type' || (i % 12),
		       'standard', CASE WHEN i % 50 = 0 THEN 'digest' ELSE 'sent' END, 'run' || lpad((i / 10)::text, 6, '0'),
		       TIMESTAMPTZ '2026-01-01' + i * interval '1 second'
		FROM generate_series(1, $1::int) AS i`, n); err != nil {
		t.Fatalf("fill: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), `VACUUM ANALYZE events`); err != nil {
		t.Fatalf("analyze: %v", err)
	}
}

// The partial and compound indexes of milestone 43c serve their queries.
func TestPostgresReportQueriesUseTheirIndexes(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	fillReports(t, conn, 20000)
	ctx := context.Background()
	for _, c := range []struct {
		name, index, query string
		args               []any
	}{
		{"steps", "events_trace", traceStepsQuery(NewPostgresRepository(nil).inTenant()), []any{pq.Array([]string{"run000100"})}},
		{"held", "events_held_idx", heldQuery(NewPostgresRepository(nil).inTenant()), []any{time.Date(2026, 1, 1, 5, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), "", 501}},
		{"held after a cursor id", "events_held_idx", heldQuery(NewPostgresRepository(nil).inTenant()), []any{time.Date(2026, 1, 1, 5, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), "e0018000", 501}},
		{"last of a source", "events_", sourceLastQuery(NewPostgresRepository(nil).inTenant()), []any{"github"}},
	} {
		rows, err := conn.QueryContext(ctx, `EXPLAIN `+c.query, c.args...)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var plan strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			plan.WriteString(line + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s:\n%s", c.name, plan.String())
		if !strings.Contains(plan.String(), c.index) || strings.Contains(plan.String(), "Seq Scan") {
			t.Errorf("%s must use %s:\n%s", c.name, c.index, plan.String())
		}
	}
}

// BenchmarkReports times each read of milestone 43c. RecentTraceIDs and SourceSummary aggregate
// every retained row, so their time grows with the table.
func BenchmarkReports(b *testing.B) {
	for _, size := range []int{1_000, 10_000, 100_000} {
		conn := dbtest.OpenIsolated(b)
		fillReports(b, conn, size)
		repo := NewPostgresRepository(conn)
		ctx := context.Background()
		for name, read := range map[string]func() error{
			"traces": func() error {
				ids, err := repo.RecentTraceIDs(ctx, 30)
				if err != nil {
					return err
				}
				_, err = repo.TraceSteps(ctx, ids)
				return err
			},
			"held": func() error {
				_, err := repo.Held(ctx, HeldCursor{At: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 501)
				return err
			},
			"source": func() error {
				_, err := repo.SourceSummary(ctx, "github", 8)
				return err
			},
		} {
			b.Run(fmt.Sprintf("%s/events=%d", name, size), func(b *testing.B) {
				for i := 0; i < b.N; i++ {
					if err := read(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
