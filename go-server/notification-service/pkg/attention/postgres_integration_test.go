//go:build integration

package attention

import (
	"fmt"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
)

// TestPostgresDigestStoreContract runs the same checks as the memory store against a real database.
func TestPostgresDigestStoreContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "digests")
	digestStoreContract(t, NewPostgresDigestStore(conn))
}

// TestDigestCursorOnPostgres proves decision H5 on PostgreSQL: 503 held events at one time go in
// two digests, and each event is in exactly one of them.
func TestDigestCursorOnPostgres(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	repo := event.NewPostgresRepository(conn)
	events := tied(maxDigestEvents+3, t0.Add(time.Hour), func(i int) string { return fmt.Sprintf("e%03d", i) })
	for _, e := range events {
		if err := repo.Save(ctx, e); err != nil {
			t.Fatalf("save %s: %v", e.ID, err)
		}
	}
	// The store lists digests by creation time, so each digest needs a later time than the last.
	now := t0.Add(10 * time.Hour)
	clock := func() time.Time { now = now.Add(time.Second); return now }
	h := NewHeuristic()
	g := NewGenerator(repo, NewPostgresDigestStore(conn), h, h, nil, nil).WithClock(clock)
	if _, seen := runDigests(t, g, maxDigestEvents, 3); len(seen) != len(events) {
		t.Fatalf("covered %d events; want %d", len(seen), len(events))
	}
}

// TestPostgresDigestStoreBinaryParameters runs the contract with binary_parameters=yes.
func TestPostgresDigestStoreBinaryParameters(t *testing.T) {
	digestStoreContract(t, NewPostgresDigestStore(dbtest.OpenBinary(t)))
}
