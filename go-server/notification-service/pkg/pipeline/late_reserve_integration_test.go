//go:build integration

package pipeline

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// lateReserve gives no answer until release, then reserves with a live context, as a write that
// the service abandoned and the database still runs.
type lateReserve struct {
	EventStore
	release chan struct{}
	done    chan error
}

func (l *lateReserve) Reserve(_ context.Context, evt event.Event, lease time.Duration) error {
	<-l.release
	err := l.EventStore.Reserve(context.Background(), evt, lease)
	l.done <- err
	return err
}

// The memory store does not model takeOverStale, so this runs on PostgreSQL. A reservation that
// lands after Save and Complete must not turn the sent row back into "sending".
func TestLateReserveAfterSendCannotLeaveSending(t *testing.T) {
	conn := dbtest.Open(t)
	repo := event.NewPostgresRepository(conn)
	store := &lateReserve{EventStore: repo, release: make(chan struct{}), done: make(chan error, 1)}
	defer func() {
		select {
		case <-store.release:
		default:
			close(store.release)
		}
	}()
	provider := &recordingProvider{}
	p := newPipelineWith(store, provider, []policy.Rule{criticalPRRule})
	id := fmt.Sprintf("late-%d", time.Now().UnixNano())

	if _, err := p.Handle(context.Background(), prEvent(id)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	wantState(t, repo, id, event.ReservationDone)

	close(store.release)
	if err := <-store.done; err == nil {
		t.Fatal("the late reservation succeeded over a sent row")
	}
	wantState(t, repo, id, event.ReservationDone)
	if len(provider.sent) != 1 {
		t.Fatalf("sends = %d, want 1", len(provider.sent))
	}
}
