package overrides

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

type flakyStore struct {
	*MemoryStore
	down atomic.Bool
}

var errDown = errors.New("down")

func (f *flakyStore) Load(ctx context.Context) ([]Override, error) {
	if f.down.Load() {
		return nil, errDown
	}
	return f.MemoryStore.Load(ctx)
}

func replica(t *testing.T, store Store) *Service {
	t.Helper()
	s, err := NewService(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var pr = event.Event{Source: "github", EventType: "pull_request", AttentionClass: event.AttentionStandard}

func TestAnOverrideOnOneReplicaReachesAnotherWithinTheInterval(t *testing.T) {
	store := &flakyStore{MemoryStore: NewMemoryStore()}
	a, b := replica(t, store), replica(t, store)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.KeepFresh(ctx, 5*time.Millisecond); close(done) }()
	defer func() { cancel(); <-done }()

	if _, err := a.Upsert(context.Background(), Override{Mode: ModeNever, Source: "github", CreatedBy: "ann"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		if d, ok := b.Decide(pr); ok && d.Mode == ModeNever {
			return
		}
		select {
		case <-deadline:
			t.Fatal("the other replica never applied the override")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestRefreshSwapsOnChangeAndKeepsTheLastGoodSetOnFailure(t *testing.T) {
	ctx := context.Background()
	store := &flakyStore{MemoryStore: NewMemoryStore()}
	a, b := replica(t, store), replica(t, store)
	saved, err := a.Upsert(ctx, Override{Mode: ModeNever, Source: "github", CreatedBy: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := b.Refresh(ctx); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if changed, err := b.Refresh(ctx); err != nil || changed {
		t.Fatalf("unchanged: changed=%v err=%v", changed, err)
	}
	store.down.Store(true)
	if _, err := b.Refresh(ctx); !errors.Is(err, errDown) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := b.Decide(pr); !ok {
		t.Fatal("a failed reload must keep the cached override")
	}
	store.down.Store(false)
	if err := a.Delete(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	if changed, err := b.Refresh(ctx); err != nil || !changed {
		t.Fatalf("after delete: changed=%v err=%v", changed, err)
	}
	if _, ok := b.Decide(pr); ok {
		t.Fatal("the removed override still applies")
	}
	b.KeepFresh(ctx, 0) // returns at once
}
