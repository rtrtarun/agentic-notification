//go:build integration

package attention

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/schedule"
)

// alwaysHeld returns one held event at the end of each time window. Thus each digest run has data.
type alwaysHeld struct{}

func (alwaysHeld) Held(_ context.Context, _ event.HeldCursor, to time.Time, _ int) ([]event.Event, error) {
	return []event.Event{held("a", "star", to, event.DecisionDigest, nil)}, nil
}

// TestSchedulersShareOneScheduleOnPostgres runs three replicas on one database at an interval of one
// second. Together they make one digest in each interval. No two time windows overlap.
func TestSchedulersShareOneScheduleOnPostgres(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	store := NewPostgresDigestStore(conn)
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		g := NewGenerator(alwaysHeld{}, store, NewHeuristic(), NewHeuristic(), nil, nil).
			WithLeases(schedule.NewPostgresStore(conn))
		wg.Add(1)
		go func() {
			defer wg.Done()
			NewScheduler(g, time.Second, nil).Run(c)
		}()
	}
	wg.Wait()

	list, err := store.List(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	// The test runs for 10 seconds. Each run can start a little late, thus the count has a range.
	if len(list) < 8 || len(list) > 11 {
		t.Fatalf("digests = %d, want about 10", len(list))
	}
	for i := 1; i < len(list); i++ { // newest first
		if list[i-1].From.Before(list[i].To) {
			t.Fatalf("windows overlap: %v starts before %v ends", list[i-1].From, list[i].To)
		}
	}
}
