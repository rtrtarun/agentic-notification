//go:build integration

package event

import (
	"context"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresHeldNeverReturnsACriticalRow proves on PostgreSQL that a critical row with the
// decision status digest is not read for a digest. The same holds for a merged row. A personal
// digest and the workspace digest both read through Held.
func TestPostgresHeldNeverReturnsACriticalRow(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO events (id, source, event_type, attention_class, decision_status, merged_into, created_at) VALUES
		('crit',   'github', 'security_advisory', 'critical', 'digest', NULL,   TIMESTAMPTZ '2026-01-01 10:00:00+00'),
		('merged', 'github', 'star',              'standard', 'digest', 'keep', TIMESTAMPTZ '2026-01-01 10:00:01+00'),
		('keep',   'github', 'star',              'standard', 'digest', NULL,   TIMESTAMPTZ '2026-01-01 10:00:02+00')`); err != nil {
		t.Fatalf("insert: %v", err)
	}
	got, err := NewPostgresRepository(conn).Held(ctx, HeldCursor{}, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "keep" {
		ids := []string{}
		for _, e := range got {
			ids = append(ids, e.ID)
		}
		t.Fatalf("held = %v, want only keep: a critical or merged row must never be held for a digest", ids)
	}
}
