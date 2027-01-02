//go:build integration

package insights_test

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/inbox"
	"github.com/agentpulse/notification-service/pkg/insights"
)

// postgresFixture empties the database, which must be the test's own: analytics read every row.
func postgresFixture(t testing.TB, conn *sql.DB) fixture {
	t.Helper()
	dbtest.Clear(t, conn, "events") // state and trail rows go with their events
	return fixture{
		events: event.NewPostgresRepository(conn),
		state:  inbox.NewPostgresRepository(conn),
		store:  insights.NewPostgresStore(conn),
	}
}

func TestPostgresStoreContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	storeContract(t, func(t *testing.T) fixture { return postgresFixture(t, conn) })
}

// A range holds more than 1000 events, the old window. Every one is counted.
func TestPostgresAnalyticsCountsBeyondTheOldWindow(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	f := postgresFixture(t, conn)
	const total = 2500
	if _, err := conn.ExecContext(context.Background(), `
		INSERT INTO events (id, source, event_type, attention_class, decision_status, payload, created_at)
		SELECT 'b' || i, 'github', 'push', CASE WHEN i % 100 = 0 THEN 'critical' ELSE 'standard' END, 'sent', '{}',
			$1::timestamptz - i * INTERVAL '1 minute'
		FROM generate_series(1, $2::int) i`, storeNow, total); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.Analytics(context.Background(), insights.Range30d, storeNow)
	if err != nil {
		t.Fatal(err)
	}
	if got.Totals.Events != total || got.Totals.Critical != total/100 || got.Totals.Delivered != total {
		t.Fatalf("totals = %+v, want %d events, %d critical", got.Totals, total, total/100)
	}
	if got.Attention.OpenCritical != total/100 {
		t.Errorf("open critical = %d, want %d", got.Attention.OpenCritical, total/100)
	}
}

// The hosted workspaces keep to their own rows, and the console never sees theirs.
func TestPostgresStoreWorkspaceIsolation(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	f := postgresFixture(t, conn)
	const hosted = "~aaaaaaaaaaaaaaaaaaaaaaaaaa"
	ctx := context.Background()
	for _, e := range []event.Event{
		sent("mine", event.AttentionStandard, "github", "acme/api", "push", ago(time.Hour)),
		sent("mine-critical", event.AttentionCritical, "github", "acme/api", "push", ago(time.Hour)),
	} {
		e.TenantID = hosted
		if err := f.events.Save(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.events.Save(ctx, sent("console", event.AttentionStandard, "github", "acme/api", "push", ago(time.Hour))); err != nil {
		t.Fatal(err)
	}
	scoped, err := insights.NewPostgresStore(conn).ForTenant(hosted)
	if err != nil {
		t.Fatal(err)
	}
	got, err := scoped.Analytics(ctx, insights.Range24h, storeNow)
	if err != nil || got.Totals.Events != 2 || got.Totals.Critical != 1 {
		t.Fatalf("hosted totals = %+v, %v; want its own 2 events", got.Totals, err)
	}
	console, err := f.store.Analytics(ctx, insights.Range24h, storeNow)
	if err != nil || console.Totals.Events != 1 {
		t.Fatalf("console totals = %+v, %v; want its own event", console.Totals, err)
	}
	if only, err := scoped.ByIDs(ctx, []string{"console", "mine"}); err != nil || len(only) != 1 || only[0].ID != "mine" {
		t.Fatalf("hosted by ids = %+v, %v", only, err)
	}
	if _, err := insights.NewPostgresStore(conn).ForTenant("not a tenant"); err == nil {
		t.Error("a name that is not a workspace was accepted")
	}
}

// seedMany inserts n console events a minute apart back from storeNow, a third of them read.
func seedMany(b *testing.B, conn *sql.DB, n int) {
	b.Helper()
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO events (id, source, event_type, repository, attention_class, decision_status, decision_reason, payload, created_at)
		 SELECT 'e' || i, 'src' || (i % 20), 'type' || (i % 30), 'acme/repo' || (i % 50),
			(ARRAY['critical','standard','standard','background'])[1 + i % 4],
			(ARRAY['sent','queued','digest','budget_exceeded','delayed'])[1 + i % 5],
			'reason ' || i, '{}', $1::timestamptz - i * INTERVAL '10 seconds'
		 FROM generate_series(1, $2::int) i`,
		`INSERT INTO notification_state (event_id, read_at)
		 SELECT id, created_at + INTERVAL '30 seconds' FROM events WHERE substring(id FROM 2)::int % 3 = 0`,
		`ANALYZE events`,
		`ANALYZE notification_state`,
	} {
		var args []any
		if strings.Contains(stmt, "generate_series") {
			args = []any{storeNow, n}
		}
		if _, err := conn.ExecContext(ctx, stmt, args...); err != nil {
			b.Fatal(err)
		}
	}
}

// benchmarkAt runs op against stores of growing size and reports the p95 latency.
func benchmarkAt(b *testing.B, op func(ctx context.Context, f fixture) error) {
	conn := dbtest.OpenIsolated(b)
	for _, size := range []int{1_000, 10_000, 100_000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			f := postgresFixture(b, conn)
			seedMany(b, conn, size)
			var took []time.Duration
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				start := time.Now()
				if err := op(context.Background(), f); err != nil {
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

func BenchmarkAnalytics30d(b *testing.B) {
	benchmarkAt(b, func(ctx context.Context, f fixture) error {
		_, err := f.store.Analytics(ctx, insights.Range30d, storeNow)
		return err
	})
}

func BenchmarkAnalytics24h(b *testing.B) {
	benchmarkAt(b, func(ctx context.Context, f fixture) error {
		_, err := f.store.Analytics(ctx, insights.Range24h, storeNow)
		return err
	})
}

func BenchmarkRecent(b *testing.B) {
	benchmarkAt(b, func(ctx context.Context, f fixture) error {
		_, err := f.store.Recent(ctx, 200)
		return err
	})
}
