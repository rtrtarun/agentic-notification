package preferences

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

func (f *flakyStore) Load(ctx context.Context) (Preferences, bool, error) {
	if f.down.Load() {
		return Preferences{}, false, errDown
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

func muteGitHub() Preferences {
	p := Default()
	p.MutedSources = []string{"github"}
	return p
}

func TestAPreferenceOnOneReplicaReachesAnotherWithinTheInterval(t *testing.T) {
	store := &flakyStore{MemoryStore: NewMemoryStore()}
	a, b := replica(t, store), replica(t, store)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.KeepFresh(ctx, 5*time.Millisecond); close(done) }()
	defer func() { cancel(); <-done }()

	if _, err := a.Update(context.Background(), muteGitHub()); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		if _, ok := b.Decide(pr); ok {
			return
		}
		select {
		case <-deadline:
			t.Fatal("the other replica never applied the preference")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestRefreshSwapsOnChangeAndKeepsTheLastGoodSetOnFailure(t *testing.T) {
	ctx := context.Background()
	store := &flakyStore{MemoryStore: NewMemoryStore()}
	a, b := replica(t, store), replica(t, store)
	if changed, err := b.Refresh(ctx); err != nil || changed {
		t.Fatalf("nothing stored is the defaults already: changed=%v err=%v", changed, err)
	}
	if _, err := a.Update(ctx, muteGitHub()); err != nil {
		t.Fatal(err)
	}
	if changed, err := b.Refresh(ctx); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	store.down.Store(true)
	if _, err := b.Refresh(ctx); !errors.Is(err, errDown) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := b.Decide(pr); !ok {
		t.Fatal("a failed reload must keep the cached preferences")
	}
	critical := pr
	critical.AttentionClass = event.AttentionCritical
	if _, ok := b.Decide(critical); ok {
		t.Fatal("a critical event is never adjusted")
	}
	b.KeepFresh(ctx, 0) // returns at once
}
