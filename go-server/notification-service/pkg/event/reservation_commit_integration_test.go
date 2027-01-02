//go:build integration

package event

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// Decision A5: the reservation commits only while the caller waits. When the caller stops
// before the commit, the write is rolled back and leaves no row.
func TestAbandonedReserveLeavesNoRow(t *testing.T) {
	conn := dbtest.Open(t)
	r := NewPostgresRepository(conn)
	id := fmt.Sprintf("abandon-%d", time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.beforeReserveCommit = func(*sql.Tx) { cancel() } // the caller stops after the INSERT

	if err := r.Reserve(ctx, reservedEvent(id), liveLease); err == nil {
		t.Fatal("Reserve answered success for an abandoned call")
	}
	got, err := NewPostgresRepository(conn).Lookup(context.Background(), id)
	if err != nil || got != ReservationAbsent {
		t.Fatalf("state = %v, err = %v; want absent", got, err)
	}
}

// The reservation transaction cannot idle for long: a caller that stops between two statements
// must not hold a lock on the row.
func TestReserveTransactionHasAnIdleTimeout(t *testing.T) {
	conn := dbtest.Open(t)
	r := NewPostgresRepository(conn)
	var setting string
	r.beforeReserveCommit = func(tx *sql.Tx) {
		if err := tx.QueryRow(`SHOW idle_in_transaction_session_timeout`).Scan(&setting); err != nil {
			t.Error(err)
		}
	}
	id := fmt.Sprintf("idle-%d", time.Now().UnixNano())
	if err := r.Reserve(context.Background(), reservedEvent(id), liveLease); err != nil {
		t.Fatal(err)
	}
	if setting != "5s" {
		t.Fatalf("idle_in_transaction_session_timeout = %q, want 5s", setting)
	}
	if got, _ := r.Lookup(context.Background(), id); got != ReservationInFlight {
		t.Fatalf("state = %v, want in flight", got)
	}
}
