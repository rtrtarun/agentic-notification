package pipeline

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

func TestBoundedCallReturnsTheResult(t *testing.T) {
	got, err := boundedCall(context.Background(), time.Second, func(context.Context) (int, error) { return 7, nil })
	if err != nil || got != 7 {
		t.Fatalf("got %d, err %v", got, err)
	}
	want := errors.New("boom")
	if _, err := boundedCall(context.Background(), time.Second, func(context.Context) (int, error) { return 0, want }); !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

// A call that ignores its context must still stop the wait of the caller at the limit.
func TestBoundedCallStopsWaitingForACallThatIgnoresItsContext(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var seen context.Context
	var mu sync.Mutex
	start := time.Now()
	_, err := boundedCall(context.Background(), 50*time.Millisecond, func(ctx context.Context) (int, error) {
		mu.Lock()
		seen = ctx
		mu.Unlock()
		<-release
		return 1, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want a deadline error", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("took %v", took)
	}
	mu.Lock()
	defer mu.Unlock()
	if seen.Err() == nil {
		t.Fatal("the abandoned call still has a live context")
	}
}

// The context of the caller ends the wait too.
func TestBoundedCallStopsWhenTheCallerContextEnds(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := boundedCall(ctx, time.Minute, func(context.Context) (int, error) { <-release; return 0, nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// stuckReserve ignores its context and records the event it is given, as a driver stuck in a
// socket write does.
type stuckReserve struct {
	EventStore
	release chan struct{}
	got     chan event.Event
}

func (s *stuckReserve) Reserve(_ context.Context, evt event.Event, _ time.Duration) error {
	s.got <- evt
	<-s.release
	return nil
}

// A driver that ignores its context cannot hold a critical event: after reserveTimeout the alert
// is sent without the guard, as Java does.
func TestCriticalReserveThatIgnoresItsContextStillSendsTheAlert(t *testing.T) {
	repo := event.NewInMemoryRepository()
	store := &stuckReserve{EventStore: repo, release: make(chan struct{}), got: make(chan event.Event, 1)}
	defer close(store.release)
	provider := &recordingProvider{}
	p := newPipelineWith(store, provider, []policy.Rule{criticalPRRule})

	start := time.Now()
	out, err := p.Handle(context.Background(), prEvent("c1"))
	took := time.Since(start)

	if err != nil || len(provider.sent) != 1 || out.DecisionState.Status != event.DecisionSent {
		t.Fatalf("err = %v, sends %d", err, len(provider.sent))
	}
	if took < reserveTimeout || took > reserveTimeout+3*time.Second {
		t.Fatalf("took %v, want about %v", took, reserveTimeout)
	}
	wantState(t, repo, "c1", event.ReservationDone)
}

// The abandoned call must not read the event while the send changes it.
func TestAbandonedReserveGetsACopyOfTheEvent(t *testing.T) {
	repo := event.NewInMemoryRepository()
	store := &stuckReserve{EventStore: repo, release: make(chan struct{}), got: make(chan event.Event, 1)}
	defer close(store.release)
	p := newPipelineWith(store, &recordingProvider{}, []policy.Rule{criticalPRRule})

	evt := prEvent("c1")
	evt.Payload = map[string]any{"nested": map[string]any{"k": "v"}}
	out, err := p.Handle(context.Background(), evt)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	seen := <-store.got
	if seen.DecisionState == out.DecisionState {
		t.Error("the abandoned call shares DecisionState with the event that the send changes")
	}
	if seen.DecisionState != nil && seen.DecisionState.Status == event.DecisionSent {
		t.Errorf("the abandoned call sees the status %q", seen.DecisionState.Status)
	}
	out.Payload["nested"].(map[string]any)["k"] = "changed"
	if seen.Payload["nested"].(map[string]any)["k"] != "v" {
		t.Error("the abandoned call shares the payload")
	}
}

// hungLookupIgnoringContext does not return when its context ends.
type hungLookupIgnoringContext struct {
	EventStore
	release chan struct{}
}

func (h hungLookupIgnoringContext) Lookup(context.Context, string) (event.ReservationState, error) {
	<-h.release
	return event.ReservationAbsent, nil
}

func TestCriticalLookupThatIgnoresItsContextStillSendsTheAlert(t *testing.T) {
	repo := event.NewInMemoryRepository()
	store := hungLookupIgnoringContext{EventStore: repo, release: make(chan struct{})}
	defer close(store.release)
	provider := &recordingProvider{}
	p := newPipelineWith(store, provider, []policy.Rule{criticalPRRule})

	start := time.Now()
	_, err := p.Handle(context.Background(), prEvent("c1"))
	took := time.Since(start)

	if err != nil || len(provider.sent) != 1 {
		t.Fatalf("err = %v, sends %d", err, len(provider.sent))
	}
	if took < lookupTimeout || took > lookupTimeout+3*time.Second {
		t.Fatalf("took %v, want about %v", took, lookupTimeout)
	}
}

// Decision CG5: the read and the reservation both fail. The critical event is still sent once,
// inline, and it does not reach AI.
func TestCriticalFailedLookupAndFailedReserveStillSends(t *testing.T) {
	repo := event.NewInMemoryRepository()
	flaky := &flakyRepo{EventStore: repo, existsErr: errors.New("read down secret-detail")}
	store := &failingReserve{EventStore: flaky, err: errors.New("write down secret-detail")}
	provider := &recordingProvider{}
	logs := &bytes.Buffer{}
	p := newPipelineWith(store, provider, []policy.Rule{criticalPRRule}).
		WithLogger(slog.New(slog.NewTextHandler(logs, nil)))

	out, err := p.Handle(context.Background(), prEvent("c1"))
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(provider.sent) != 1 || out.DecisionState.Status != event.DecisionSent {
		t.Fatalf("sends %d, status %s", len(provider.sent), out.DecisionState.Status)
	}
	if out.AttentionClass != event.AttentionCritical || out.DecisionState.ModelVersion != "" {
		t.Errorf("class %q, model %q", out.AttentionClass, out.DecisionState.ModelVersion)
	}
	if strings.Contains(logs.String(), "secret-detail") || !strings.Contains(logs.String(), "event_id=c1") {
		t.Errorf("logs must name the event id only:\n%s", logs.String())
	}
	wantState(t, repo, "c1", event.ReservationDone)
}
