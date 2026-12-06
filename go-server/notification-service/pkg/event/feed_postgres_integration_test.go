//go:build integration

package event

import (
	"context"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresFeedContract runs the in-app feed contract against a real database. It uses an
// isolated database because other tests clear the events table.
func TestPostgresFeedContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	feedContract(t, NewPostgresRepository(conn))
}

// TestPostgresFeedUsesIndex checks the feed query is served by events_in_app_feed_idx. The
// planner is pushed off sequential scans because a table this small would otherwise use one.
func TestPostgresFeedUsesIndex(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	repo := NewPostgresRepository(conn)
	ctx := context.Background()
	for _, id := range []string{"ix-1", "ix-2", "ix-3"} {
		if err := repo.Save(ctx, feedEvent(id, "acme", "u1", true, DecisionSent, baseFeedTime)); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.QueryContext(ctx, `EXPLAIN SELECT `+eventColumns+`, title, body FROM events
		WHERE tenant_id = $1 AND recipient_id = $2 AND tenant_id <> 'default' AND in_app
		  AND merged_into IS NULL AND decision_status IS DISTINCT FROM 'merged'
		  AND (created_at, id) < ($3, $4)
		ORDER BY created_at DESC, id DESC LIMIT $5`, "acme", "u1", baseFeedTime.Add(1), "zz", int64(8))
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
	if !strings.Contains(plan.String(), "events_in_app_feed_idx") {
		t.Fatalf("the feed query does not use events_in_app_feed_idx:\n%s", plan.String())
	}
	t.Logf("query plan:\n%s", plan.String())
}
