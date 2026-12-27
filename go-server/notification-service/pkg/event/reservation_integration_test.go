//go:build integration

package event

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

func TestPostgresReservationContract(t *testing.T) {
	conn := dbtest.Open(t)
	// Ids are unique per run: the database is shared with other packages' tests.
	reservationContract(t, NewPostgresRepository(conn), fmt.Sprintf("res-%d-", time.Now().UnixNano()))
}

func TestReserveRaceHasOneWinner(t *testing.T) {
	conn := dbtest.Open(t)
	conn.SetMaxOpenConns(20)
	r := NewPostgresRepository(conn)
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		stale bool
	}{{"new id", false}, {"stale reservation", true}} {
		t.Run(tc.name, func(t *testing.T) {
			id := fmt.Sprintf("race-%d", time.Now().UnixNano())
			if tc.stale {
				if err := r.Reserve(ctx, reservedEvent(id), staleLease); err != nil {
					t.Fatal(err)
				}
			}
			start := make(chan struct{})
			results := make(chan error, 20)
			var wg sync.WaitGroup
			for i := 0; i < 20; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					results <- r.Reserve(ctx, reservedEvent(id), liveLease)
				}()
			}
			close(start)
			wg.Wait()
			close(results)
			won := 0
			for err := range results {
				switch {
				case err == nil:
					won++
				case !errors.Is(err, ErrReservationHeld):
					t.Errorf("unexpected error: %v", err)
				}
			}
			if won != 1 {
				t.Fatalf("%d callers reserved the id, want 1", won)
			}
		})
	}
}
