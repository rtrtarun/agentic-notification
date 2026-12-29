//go:build integration

package event

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/pagination"
)

// TestPostgresQueryContract runs the lookup and page contract on an isolated database, because a
// page shows every console event in the table.
func TestPostgresQueryContract(t *testing.T) {
	queryContract(t, NewPostgresRepository(dbtest.OpenIsolated(t)))
}

// fill inserts n console events, one per second, with plain SQL.
func fill(t testing.TB, conn *sql.DB, n int) {
	t.Helper()
	if _, err := conn.ExecContext(context.Background(), `
		INSERT INTO events (id, source, event_type, attention_class, decision_status, created_at)
		SELECT 'e' || lpad(i::text, 7, '0'), 'github', 'push', 'standard', 'queued', TIMESTAMPTZ '2026-01-01' + i * interval '1 second'
		FROM generate_series(1, $1::int) AS i`, n); err != nil {
		t.Fatalf("fill: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), `ANALYZE events`); err != nil {
		t.Fatalf("analyze: %v", err)
	}
}

// A keyset page is read from events_tenant_created_id_idx: no sort and no sequential scan.
func TestPostgresPageUsesIndex(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	fill(t, conn, 5000)
	query, args := pageStatement(NewPostgresRepository(nil).inTenant(), PageQuery{Before: &pagination.Cursor{At: queryBase, ID: "e0002500"}}, 50)
	rows, err := conn.QueryContext(context.Background(), `EXPLAIN `+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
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
	got := plan.String()
	if !strings.Contains(got, "events_tenant_created_id_idx") || strings.Contains(got, "Sort") || !strings.Contains(got, "Index Cond: ") ||
		!strings.Contains(got, "ROW(") {
		t.Errorf("the page must be an index range scan:\n%s", got)
	}
}

// BenchmarkPage reads a page from the middle of the table; its time must not grow with the table.
func BenchmarkPage(b *testing.B) {
	for _, size := range []int{1_000, 10_000, 100_000} {
		b.Run(fmt.Sprintf("events=%d", size), func(b *testing.B) {
			conn := dbtest.OpenIsolated(b)
			fill(b, conn, size)
			repo := NewPostgresRepository(conn)
			ctx := context.Background()
			newest, _, err := repo.Page(ctx, PageQuery{Limit: DefaultListLimit})
			if err != nil {
				b.Fatal(err)
			}
			middle := newest[len(newest)/2]
			q := PageQuery{Before: &pagination.Cursor{At: middle.CreatedAt, ID: middle.ID}, Limit: 50}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, _, err := repo.Page(ctx, q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
