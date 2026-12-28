package overrides

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// slowStore reads, then holds the result back once, so the read is older than any write made meanwhile.
type slowStore struct {
	*MemoryStore
	armed            atomic.Bool
	entered, release chan struct{}
}

func (s *slowStore) Load(ctx context.Context) ([]Override, error) {
	list, err := s.MemoryStore.Load(ctx)
	if s.armed.CompareAndSwap(true, false) {
		close(s.entered)
		<-s.release
	}
	return list, err
}

func TestAReloadNeverOverwritesANewerWrite(t *testing.T) {
	ctx := context.Background()
	store := &slowStore{MemoryStore: NewMemoryStore(), entered: make(chan struct{}), release: make(chan struct{})}
	s := replica(t, store)
	store.armed.Store(true)
	reloaded, written := make(chan error, 1), make(chan error, 1)
	go func() { _, err := s.Refresh(ctx); reloaded <- err }()
	<-store.entered
	go func() {
		_, err := s.Upsert(ctx, Override{Mode: ModeNever, Source: "github", CreatedBy: "ann"})
		written <- err
	}()
	// The write waits for the reload. Without that it finishes here, and the old read then removes it.
	var writeErr error
	early := false
	select {
	case writeErr = <-written:
		early = true
	case <-time.After(100 * time.Millisecond):
	}
	close(store.release)
	if err := <-reloaded; err != nil {
		t.Fatal(err)
	}
	if !early {
		writeErr = <-written
	}
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, ok := s.Decide(pr); !ok {
		t.Fatal("the reload overwrote a newer write")
	}
}
