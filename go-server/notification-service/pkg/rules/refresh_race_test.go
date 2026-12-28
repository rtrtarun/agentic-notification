package rules

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// slowStore reads, then holds the result back once, so the read is older than any edit made meanwhile.
type slowStore struct {
	*MemoryStore
	armed            atomic.Bool
	entered, release chan struct{}
}

func (s *slowStore) List(ctx context.Context) ([]policy.Rule, error) {
	list, err := s.MemoryStore.List(ctx)
	if s.armed.CompareAndSwap(true, false) {
		close(s.entered)
		<-s.release
	}
	return list, err
}

func TestAReloadNeverOverwritesANewerEdit(t *testing.T) {
	ctx := context.Background()
	store := &slowStore{MemoryStore: NewMemoryStore(), entered: make(chan struct{}), release: make(chan struct{})}
	s, engine := replica(t, store)
	store.armed.Store(true)
	reloaded, edited := make(chan error, 1), make(chan error, 1)
	go func() { _, err := s.Refresh(ctx); reloaded <- err }()
	<-store.entered
	go func() { _, err := s.Create(ctx, deployRule); edited <- err }()
	// The edit waits for the reload. Without that it finishes here, and the old read then removes it.
	var editErr error
	early := false
	select {
	case editErr = <-edited:
		early = true
	case <-time.After(100 * time.Millisecond):
	}
	close(store.release)
	if err := <-reloaded; err != nil {
		t.Fatal(err)
	}
	if !early {
		editErr = <-edited
	}
	if editErr != nil {
		t.Fatal(editErr)
	}
	if got := classOf(engine, "ci", "deploy_failed"); got != event.AttentionCritical {
		t.Fatalf("the reload overwrote a newer edit: class %q", got)
	}
}
