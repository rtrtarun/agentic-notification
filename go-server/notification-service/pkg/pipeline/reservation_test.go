package pipeline

import (
	"bytes"
	"context"
	"errors"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/dedup"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/overrides"
	"github.com/agentpulse/notification-service/pkg/policy"
)

const (
	concurrentRequests = 10
	testWait           = 5 * time.Second
)

// gateProvider holds every send until release is closed, so a send stays in flight.
type gateProvider struct {
	sends   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func newGate() *gateProvider {
	return &gateProvider{entered: make(chan struct{}, concurrentRequests), release: make(chan struct{})}
}

func (g *gateProvider) Send(context.Context, notification.NotificationRequest) error {
	g.sends.Add(1)
	g.entered <- struct{}{}
	<-g.release
	return nil
}

func (g *gateProvider) Name() string { return "gate" }

func prEvent(id string) event.Event {
	return event.Event{ID: id, Source: "github", EventType: "pull_request", Repository: "a/b"}
}

func awaitEntry(t *testing.T, g *gateProvider) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(testWait):
		t.Fatal("the send never started")
	}
}

// handleConcurrently runs n Handle calls for the same event while the first send is held, and
// returns how many succeeded, were told to retry and were duplicates.
func handleConcurrently(t *testing.T, p *Pipeline, g *gateProvider, evt func() event.Event, n int) (sent, inProgress, duplicate int) {
	t.Helper()
	results := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.Handle(context.Background(), evt())
			results <- err
		}()
	}
	awaitEntry(t, g)
	// Everyone but the sender answers while the send is still held.
	count := func(err error) {
		switch {
		case err == nil:
			sent++
		case errors.Is(err, ErrDeliveryInProgress):
			inProgress++
		case errors.Is(err, ErrDuplicateDelivery):
			duplicate++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	for i := 0; i < n-1; i++ {
		select {
		case err := <-results:
			count(err)
		case <-time.After(testWait):
			t.Fatal("a concurrent request did not answer while the send was in flight")
		}
	}
	close(g.release)
	wg.Wait()
	count(<-results)
	return sent, inProgress, duplicate
}

func TestCriticalConcurrentRedeliverySendsOnce(t *testing.T) {
	g := newGate()
	repo := event.NewInMemoryRepository()
	p := newPipelineWith(repo, g, []policy.Rule{criticalPRRule})

	sent, inProgress, duplicate := handleConcurrently(t, p, g, func() event.Event { return prEvent("c1") }, concurrentRequests)
	if g.sends.Load() != 1 || sent != 1 || inProgress+duplicate != concurrentRequests-1 {
		t.Fatalf("sends %d, sent %d, in progress %d, duplicate %d", g.sends.Load(), sent, inProgress, duplicate)
	}
	if got := stored(t, repo, "c1").DecisionState.Status; got != event.DecisionSent {
		t.Fatalf("stored status = %s", got)
	}
}

func TestTenantCriticalConcurrentRedeliverySendsOnce(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	g := newGate()
	r.p.deliverySvc = delivery.NewService(g)
	evt := func() event.Event {
		e := tevt("tc1", "task.updated")
		e.Payload["priority"] = "p1_critical"
		return e
	}

	sent, inProgress, duplicate := handleConcurrently(t, r.p, g, evt, concurrentRequests)
	if g.sends.Load() != 1 || sent != 1 || inProgress+duplicate != concurrentRequests-1 {
		t.Fatalf("sends %d, sent %d, in progress %d, duplicate %d", g.sends.Load(), sent, inProgress, duplicate)
	}
}

func TestCriticalInFlightAnswersInProgressWithoutSending(t *testing.T) {
	p, repo, provider := newTestPipeline([]policy.Rule{criticalPRRule})
	ctx := context.Background()
	held := prEvent("c1")
	if err := repo.Reserve(ctx, held, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Handle(ctx, prEvent("c1")); !errors.Is(err, ErrDeliveryInProgress) {
		t.Fatalf("err = %v", err)
	}
	if len(provider.sent) != 0 || stored(t, repo, "c1").DecisionState.Status != event.DecisionSending {
		t.Fatal("an in-flight redelivery must send nothing and change nothing")
	}
}

func TestCriticalFailedSendReleasesForRetry(t *testing.T) {
	repo := event.NewInMemoryRepository()
	ctx := context.Background()
	failing := newPipelineWith(repo, failingProvider{err: errors.New("smtp down")}, []policy.Rule{criticalPRRule})
	if _, err := failing.Handle(ctx, prEvent("c1")); err == nil {
		t.Fatal("expected the send error")
	}
	if state, err := repo.Lookup(ctx, "c1"); err != nil || state != event.ReservationAbsent {
		t.Fatalf("state after a failed send = %v, %v", state, err)
	}
	provider := &recordingProvider{}
	out, err := newPipelineWith(repo, provider, []policy.Rule{criticalPRRule}).Handle(ctx, prEvent("c1"))
	if err != nil || len(provider.sent) != 1 || out.DecisionState.Status != event.DecisionSent {
		t.Fatalf("retry: err %v, sends %d", err, len(provider.sent))
	}
}

// A request cancelled during the send must still release the reservation.
func TestCriticalCancelledRequestStillReleases(t *testing.T) {
	repo := event.NewInMemoryRepository()
	ctx, cancel := context.WithCancel(context.Background())
	p := newPipelineWith(repo, cancellingProvider{cancel}, []policy.Rule{criticalPRRule})
	if _, err := p.Handle(ctx, prEvent("c1")); err == nil {
		t.Fatal("expected the send error")
	}
	if state, err := repo.Lookup(context.Background(), "c1"); err != nil || state != event.ReservationAbsent {
		t.Fatalf("state = %v, %v", state, err)
	}
}

type cancellingProvider struct{ cancel context.CancelFunc }

func (c cancellingProvider) Send(ctx context.Context, _ notification.NotificationRequest) error {
	c.cancel()
	return context.Canceled
}
func (c cancellingProvider) Name() string { return "cancelling" }

func TestCriticalStaleReservationIsTakenOver(t *testing.T) {
	p, repo, provider := newTestPipeline([]policy.Rule{criticalPRRule})
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	repo.WithClock(func() time.Time { return now })
	// What a process that crashed mid-send leaves behind.
	if err := repo.Reserve(ctx, prEvent("c1"), criticalLease); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Handle(ctx, prEvent("c1")); !errors.Is(err, ErrDeliveryInProgress) {
		t.Fatalf("within the lease: err = %v", err)
	}
	now = now.Add(criticalLease + time.Second)
	if _, err := p.Handle(ctx, prEvent("c1")); err != nil {
		t.Fatal(err)
	}
	if len(provider.sent) != 1 || stored(t, repo, "c1").DecisionState.Status != event.DecisionSent {
		t.Fatalf("sends = %d", len(provider.sent))
	}
}

// Owner decision (2026-12-27): a store that cannot reserve must not block a critical alert.
func TestCriticalReserveFailureStillSends(t *testing.T) {
	down := errors.New("db down secret-detail")
	for _, tc := range []struct {
		name    string
		saveErr error // the store after the send
		written bool  // the reservation was written although Reserve reported an error
		sends   int   // after one redelivery
	}{
		{name: "outcome stored, so a repeat is a duplicate", sends: 1},
		{name: "reservation written after all is completed", written: true, sends: 1},
		{name: "outcome not stored, so the retry sends again", saveErr: errors.New("disk full"), sends: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := event.NewInMemoryRepository()
			flaky := &flakyRepo{EventStore: repo, saveErr: tc.saveErr}
			store := &failingReserve{EventStore: flaky, err: down, written: tc.written}
			provider := &recordingProvider{}
			logs := &bytes.Buffer{}
			p := newPipelineWith(store, provider, []policy.Rule{criticalPRRule}).
				WithLogger(slog.New(slog.NewTextHandler(logs, nil)))
			ctx := context.Background()

			out, err := p.Handle(ctx, prEvent("c1"))
			if !errors.Is(err, tc.saveErr) {
				t.Fatalf("err = %v, want %v", err, tc.saveErr)
			}
			if len(provider.sent) != 1 || out.DecisionState.Status != event.DecisionSent {
				t.Fatalf("sends %d, status %s", len(provider.sent), out.DecisionState.Status)
			}
			if !strings.Contains(logs.String(), "without the duplicate guard") || !strings.Contains(logs.String(), "event_id=c1") ||
				strings.Contains(logs.String(), "secret-detail") {
				t.Errorf("warning must name the event id only:\n%s", logs.String())
			}
			_, err = p.Handle(ctx, prEvent("c1"))
			if tc.sends == 1 && !errors.Is(err, ErrDuplicateDelivery) {
				t.Fatalf("redelivery: %v", err)
			}
			if len(provider.sent) != tc.sends {
				t.Fatalf("sends after a redelivery = %d, want %d", len(provider.sent), tc.sends)
			}
		})
	}
}

// A send that fails without a reservation stores nothing, so the retry is new.
func TestCriticalReserveFailureThenSendFailureKeepsRetryPossible(t *testing.T) {
	repo := event.NewInMemoryRepository()
	store := &failingReserve{EventStore: repo, err: errors.New("db down")}
	p := newPipelineWith(store, failingProvider{err: errors.New("smtp down")}, []policy.Rule{criticalPRRule})
	if _, err := p.Handle(context.Background(), prEvent("c1")); err == nil {
		t.Fatal("expected the send error")
	}
	wantState(t, repo, "c1", event.ReservationAbsent)
}

func TestTenantCriticalReserveFailureStillSends(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	r.p.eventRepo = &failingReserve{EventStore: r.repo, err: errors.New("db down")}
	evt := func() event.Event {
		e := tevt("tc1", "task.updated")
		e.Payload["priority"] = "p1_critical"
		return e
	}
	out := r.handle(t, evt())
	if r.provider.sentCount() != 1 || out.DecisionState.Status != event.DecisionSent {
		t.Fatalf("sends %d, status %s", r.provider.sentCount(), out.DecisionState.Status)
	}
	wantState(t, r.repo, "tc1", event.ReservationDone)
	if _, err := r.p.Handle(context.Background(), evt()); !errors.Is(err, ErrDuplicateDelivery) || r.provider.sentCount() != 1 {
		t.Fatalf("redelivery: %v, sends %d", err, r.provider.sentCount())
	}
}

type failingReserve struct {
	EventStore
	err     error
	written bool // write the reservation, then report err
}

func (f *failingReserve) Reserve(ctx context.Context, evt event.Event, lease time.Duration) error {
	if f.written {
		if err := f.EventStore.Reserve(ctx, evt, lease); err != nil {
			return err
		}
	}
	return f.err
}

// A standard redelivery is not reserved; the unique delivery job keeps it to one message.
func TestStandardConcurrentRedeliveryQueuesOnce(t *testing.T) {
	p, repo, store, _ := routedPipeline(standardToSlack)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < concurrentRequests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.Handle(ctx, event.Event{ID: "s1", Source: "github", EventType: "pull_request"})
			if err != nil && !errors.Is(err, ErrDuplicateDelivery) {
				t.Errorf("handle: %v", err)
			}
		}()
	}
	wg.Wait()
	list, err := store.List(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	all, err := eventtest.All(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || len(all) != 1 {
		t.Fatalf("jobs = %d, events = %d", len(list), len(all))
	}
}

// duplicateDeduper calls every event a duplicate of another one.
type duplicateDeduper struct{}

func (duplicateDeduper) Check(context.Context, event.Event) (dedup.Result, error) {
	return dedup.Result{DedupKey: "k", ThreadID: "t", Duplicate: true, OriginalID: "earlier"}, nil
}
func (duplicateDeduper) Forget(context.Context, string, string) error { return nil }

type neverNotify struct{ calls atomic.Int32 }

func (o *neverNotify) Decide(event.Event) (overrides.Decision, bool) {
	o.calls.Add(1)
	return overrides.Decision{Mode: overrides.ModeNever, Reason: "never"}, true
}

// Everything that can hold back an ordinary event is switched on, and ten copies of a critical
// event arrive at once: it is sent once, inline, and nothing else ever sees it.
func TestCriticalReservationKeepsTheInvariant(t *testing.T) {
	repo := event.NewInMemoryRepository()
	store := delivery.NewMemoryStore()
	provider := newGate()
	model, spent := &recordingModel{}, &spyBudget{refuse: true}
	never, mute := &neverNotify{}, newQuiet()
	mute.adj.Status = event.DecisionDigest
	p := newPipelineWith(repo, provider, adaptiveRules(true)).
		WithOutbox(delivery.NewOutbox(store, delivery.Targets{Slack: []string{"https://hooks.slack.com/x"}}, map[string][]string{
			"critical": {delivery.ChannelSlack}, "standard": {delivery.ChannelSlack},
		})).
		WithClassifier(model).WithDeduper(duplicateDeduper{}).WithBudget(spent).
		WithPreferences(mute).WithOverrides(never).WithAsyncAttention().WithLogger(quiet)
	evt := func() event.Event { return event.Event{ID: "c1", Source: "github", EventType: "security_advisory"} }

	// handleConcurrently sees the send held: Handle cannot have returned before it, so it is inline.
	sent, inProgress, duplicate := handleConcurrently(t, p, provider, evt, concurrentRequests)
	if provider.sends.Load() != 1 || sent != 1 || inProgress+duplicate != concurrentRequests-1 {
		t.Fatalf("sends %d, sent %d, in progress %d, duplicate %d", provider.sends.Load(), sent, inProgress, duplicate)
	}
	if model.callCount() != 0 || spent.callCount() != 0 || never.calls.Load() != 0 {
		t.Fatalf("classifier %d, budget %d, overrides %d calls", model.callCount(), spent.callCount(), never.calls.Load())
	}
	got := stored(t, repo, "c1")
	if got.DecisionState.Status != event.DecisionSent || got.MergedInto != "" || got.AttentionClass != event.AttentionCritical || got.AttentionPending {
		t.Fatalf("stored = %s/%s merged %q", got.AttentionClass, got.DecisionState.Status, got.MergedInto)
	}
	list := jobs(t, store)
	if len(list) != 1 || !list[0].Direct {
		t.Fatalf("a critical event is only logged, never queued: %+v", list)
	}
}

// lookuper is the read side of a reservation store.
type lookuper interface {
	Lookup(ctx context.Context, id string) (event.ReservationState, error)
}

func wantState(t *testing.T, repo lookuper, id string, want event.ReservationState) {
	t.Helper()
	if got, err := repo.Lookup(context.Background(), id); err != nil || got != want {
		t.Fatalf("state of %s = %v, %v; want %v", id, got, err, want)
	}
}

func TestCriticalCompleteFailureReleasesAndResends(t *testing.T) {
	repo := event.NewInMemoryRepository()
	store := &flakyRepo{EventStore: repo, saveErr: errors.New("disk full")}
	provider := &recordingProvider{}
	p := newPipelineWith(store, provider, []policy.Rule{criticalPRRule})
	ctx := context.Background()
	if _, err := p.Handle(ctx, prEvent("c1")); !errors.Is(err, store.saveErr) {
		t.Fatalf("err = %v", err)
	}
	wantState(t, repo, "c1", event.ReservationAbsent)
	store.saveErr = nil
	if _, err := p.Handle(ctx, prEvent("c1")); err != nil || len(provider.sent) != 2 {
		t.Fatalf("retry: %v, sends %d", err, len(provider.sent))
	}
}

func TestTenantCriticalCompleteFailureReleasesAndResends(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	evt := func() event.Event {
		e := tevt("tc1", "task.updated")
		e.Payload["priority"] = "p1_critical"
		return e
	}
	r.p.eventRepo = failingSaveRepo{r.repo}
	if _, err := r.p.Handle(context.Background(), evt()); err == nil {
		t.Fatal("expected the save error")
	}
	wantState(t, r.repo, "tc1", event.ReservationAbsent)
	r.p.eventRepo = r.repo
	r.handle(t, evt())
	if r.provider.sentCount() != 2 {
		t.Fatalf("sends = %d", r.provider.sentCount())
	}
	wantState(t, r.repo, "tc1", event.ReservationDone)
}

// cancelThenSucceed cancels the request while sending, and the send still succeeds.
type cancelThenSucceed struct{ cancel context.CancelFunc }

func (c cancelThenSucceed) Send(context.Context, notification.NotificationRequest) error {
	c.cancel()
	return nil
}
func (c cancelThenSucceed) Name() string { return "cancel-then-succeed" }

func TestCriticalCancelledAfterSendStillCompletes(t *testing.T) {
	repo := event.NewInMemoryRepository()
	ctx, cancel := context.WithCancel(context.Background())
	p := newPipelineWith(repo, cancelThenSucceed{cancel}, []policy.Rule{criticalPRRule})
	if _, err := p.Handle(ctx, prEvent("c1")); err != nil {
		t.Fatal(err)
	}
	wantState(t, repo, "c1", event.ReservationDone)
	if got := stored(t, repo, "c1").DecisionState.Status; got != event.DecisionSent {
		t.Fatalf("status = %s", got)
	}
}

// cancelledReserve is a driver whose request is cancelled just after the insert commits: it
// reports the error of the context Reserve was given.
type cancelledReserve struct {
	EventStore
	cancel context.CancelFunc
}

func (c cancelledReserve) Reserve(ctx context.Context, evt event.Event, lease time.Duration) error {
	if err := c.EventStore.Reserve(ctx, evt, lease); err != nil {
		return err
	}
	c.cancel()
	return ctx.Err()
}

// liveProvider fails like a real client when its context is already cancelled.
type liveProvider struct{ recordingProvider }

func (l *liveProvider) Send(ctx context.Context, req notification.NotificationRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.recordingProvider.Send(ctx, req)
}

// A cancel that lands during Reserve stops neither the reservation nor the send.
func TestCriticalCancelDuringReserveDoesNotLockTheEvent(t *testing.T) {
	repo := event.NewInMemoryRepository()
	ctx, cancel := context.WithCancel(context.Background())
	provider := &liveProvider{}
	p := newPipelineWith(cancelledReserve{EventStore: repo, cancel: cancel}, provider, []policy.Rule{criticalPRRule})
	if _, err := p.Handle(ctx, prEvent("c1")); err != nil || len(provider.sent) != 1 {
		t.Fatalf("err = %v, sends %d", err, len(provider.sent))
	}
	wantState(t, repo, "c1", event.ReservationDone)
}

type panickingProvider struct{}

func (panickingProvider) Send(context.Context, notification.NotificationRequest) error {
	panic("provider bug")
}
func (panickingProvider) Name() string { return "panicking" }

func TestCriticalPanicInSendReleases(t *testing.T) {
	repo := event.NewInMemoryRepository()
	p := newPipelineWith(repo, panickingProvider{}, []policy.Rule{criticalPRRule})
	func() {
		defer func() {
			if got := recover(); got != "provider bug" {
				t.Errorf("recovered %v; the panic must reach the caller unchanged", got)
			}
		}()
		_, _ = p.Handle(context.Background(), prEvent("c1"))
	}()
	wantState(t, repo, "c1", event.ReservationAbsent)
}

type failingRelease struct{ EventStore }

func (failingRelease) Release(context.Context, event.Event) error { return errors.New("db down") }

func TestCriticalFailedReleaseIsTakenOverAfterLease(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	repo := event.NewInMemoryRepository().WithClock(func() time.Time { return now })
	ctx := context.Background()
	failing := newPipelineWith(failingRelease{repo}, failingProvider{err: errors.New("smtp down")}, []policy.Rule{criticalPRRule})
	if _, err := failing.Handle(ctx, prEvent("c1")); err == nil {
		t.Fatal("expected the send error")
	}
	wantState(t, repo, "c1", event.ReservationInFlight)
	now = now.Add(criticalLease + time.Second)
	provider := &recordingProvider{}
	if _, err := newPipelineWith(repo, provider, []policy.Rule{criticalPRRule}).Handle(ctx, prEvent("c1")); err != nil || len(provider.sent) != 1 {
		t.Fatalf("retry: %v, sends %d", err, len(provider.sent))
	}
	wantState(t, repo, "c1", event.ReservationDone)
}

func TestTenantCriticalStaleReservationIsTakenOver(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	evt := func() event.Event {
		e := tevt("tc1", "task.updated")
		e.Payload["priority"] = "p1_critical"
		return e
	}
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	r.repo.WithClock(func() time.Time { return now })
	if err := r.repo.Reserve(context.Background(), evt(), criticalLease); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.Handle(context.Background(), evt()); !errors.Is(err, ErrDeliveryInProgress) {
		t.Fatalf("within the lease: err = %v", err)
	}
	now = now.Add(criticalLease + time.Second)
	r.handle(t, evt())
	if r.provider.sentCount() != 1 {
		t.Fatalf("sends = %d", r.provider.sentCount())
	}
	wantState(t, r.repo, "tc1", event.ReservationDone)
}

// Lookup stops most concurrent losers; Reserve refuses the one that passed it.
func TestCriticalReserveRefusalSendsNothing(t *testing.T) {
	for _, tc := range []struct{ refusal, want error }{
		{event.ErrReservationDone, ErrDuplicateDelivery},
		{event.ErrReservationHeld, ErrDeliveryInProgress},
	} {
		provider := &recordingProvider{}
		store := &failingReserve{EventStore: event.NewInMemoryRepository(), err: tc.refusal}
		p := newPipelineWith(store, provider, []policy.Rule{criticalPRRule})
		if _, err := p.Handle(context.Background(), prEvent("c1")); !errors.Is(err, tc.want) || len(provider.sent) != 0 {
			t.Errorf("%v: err = %v, sends %d; want %v and none", tc.refusal, err, len(provider.sent), tc.want)
		}
	}
}

// saveOnlyFails refuses Save while Complete works.
type saveOnlyFails struct {
	EventStore
	err error
}

func (s saveOnlyFails) Save(context.Context, event.Event) error { return s.err }

func TestCriticalReserveFailureSaveFailsAnswersError(t *testing.T) {
	full := errors.New("disk full")
	store := &failingReserve{EventStore: saveOnlyFails{event.NewInMemoryRepository(), full}, err: errors.New("db down")}
	provider := &recordingProvider{}
	p := newPipelineWith(store, provider, []policy.Rule{criticalPRRule})
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := p.Handle(context.Background(), prEvent("c1")); !errors.Is(err, full) || len(provider.sent) != attempt {
			t.Fatalf("attempt %d: err = %v, sends %d", attempt, err, len(provider.sent))
		}
	}
}

// lateReservation returns an error from Reserve and writes the reservation later. This is the
// behaviour of a commit that completes after its deadline.
type lateReservation struct {
	*event.InMemoryRepository
	afterFirstWrite bool // land after the first finishing write; otherwise during the send
	pending         *event.Event
}

func (l *lateReservation) Reserve(_ context.Context, evt event.Event, _ time.Duration) error {
	l.pending = &evt
	return errors.New("deadline exceeded")
}

func (l *lateReservation) Save(ctx context.Context, evt event.Event) error {
	if !l.afterFirstWrite {
		l.land(ctx)
	}
	defer l.land(ctx)
	return l.InMemoryRepository.Save(ctx, evt)
}

func (l *lateReservation) Complete(ctx context.Context, evt event.Event) error {
	if !l.afterFirstWrite {
		l.land(ctx)
	}
	defer l.land(ctx)
	return l.InMemoryRepository.Complete(ctx, evt)
}

func (l *lateReservation) land(ctx context.Context) {
	if l.pending == nil {
		return
	}
	// The store refuses the reservation if it already has the event.
	_ = l.InMemoryRepository.Reserve(ctx, *l.pending, criticalLease)
	l.pending = nil
}

func TestCriticalLateReservationCommitStillEndsSent(t *testing.T) {
	for name, afterFirstWrite := range map[string]bool{
		"lands before the finishing writes":  false,
		"lands between the finishing writes": true,
	} {
		t.Run(name, func(t *testing.T) {
			repo := &lateReservation{InMemoryRepository: event.NewInMemoryRepository(), afterFirstWrite: afterFirstWrite}
			provider := &recordingProvider{}
			p := newPipelineWith(repo, provider, []policy.Rule{criticalPRRule})

			if _, err := p.Handle(context.Background(), prEvent("c1")); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			wantState(t, repo.InMemoryRepository, "c1", event.ReservationDone)
		})
	}
}

// Owner decision A1 (2026-12-28): a failed duplicate read does not stop a critical event. The
// reservation refuses the repeat.
func TestCriticalFailedLookupSendsTheAlertOnce(t *testing.T) {
	repo := event.NewInMemoryRepository()
	store := &flakyRepo{EventStore: repo, existsErr: errors.New("db down secret-detail")}
	provider := &recordingProvider{}
	logs := &bytes.Buffer{}
	p := newPipelineWith(store, provider, []policy.Rule{criticalPRRule}).
		WithLogger(slog.New(slog.NewTextHandler(logs, nil)))

	out, err := p.Handle(context.Background(), prEvent("c1"))
	if err != nil || len(provider.sent) != 1 || out.DecisionState.Status != event.DecisionSent {
		t.Fatalf("err = %v, sends %d", err, len(provider.sent))
	}
	wantState(t, repo, "c1", event.ReservationDone)
	if _, err := p.Handle(context.Background(), prEvent("c1")); !errors.Is(err, ErrDuplicateDelivery) || len(provider.sent) != 1 {
		t.Fatalf("repeat: %v, sends %d", err, len(provider.sent))
	}
	if !strings.Contains(logs.String(), "event_id=c1") || strings.Contains(logs.String(), "secret-detail") {
		t.Errorf("warning must name the event id only:\n%s", logs.String())
	}
}

func TestCriticalFailedLookupWithAHeldReservationSendsNothing(t *testing.T) {
	repo := event.NewInMemoryRepository()
	if err := repo.Reserve(context.Background(), prEvent("c1"), criticalLease); err != nil {
		t.Fatal(err)
	}
	store := &flakyRepo{EventStore: repo, existsErr: errors.New("db down")}
	provider := &recordingProvider{}
	p := newPipelineWith(store, provider, []policy.Rule{criticalPRRule})

	if _, err := p.Handle(context.Background(), prEvent("c1")); !errors.Is(err, ErrDeliveryInProgress) || len(provider.sent) != 0 {
		t.Fatalf("err = %v, sends %d", err, len(provider.sent))
	}
}

func TestTenantFailedLookup(t *testing.T) {
	down := errors.New("db down")
	critical := func() event.Event {
		e := tevt("tc1", "task.updated")
		e.Payload["priority"] = "p1_critical"
		return e
	}

	t.Run("a critical event is sent once", func(t *testing.T) {
		r := newTenantRig(t)
		r.withRules(criticalTenantRule())
		r.p.eventRepo = &flakyRepo{EventStore: r.repo, existsErr: down}

		out := r.handle(t, critical())
		if r.provider.sentCount() != 1 || out.DecisionState.Status != event.DecisionSent {
			t.Fatalf("sends %d, status %s", r.provider.sentCount(), out.DecisionState.Status)
		}
		if _, err := r.p.Handle(context.Background(), critical()); !errors.Is(err, ErrDuplicateDelivery) || r.provider.sentCount() != 1 {
			t.Fatalf("repeat: %v, sends %d", err, r.provider.sentCount())
		}
	})

	t.Run("a standard event answers the error", func(t *testing.T) {
		r := newTenantRig(t)
		r.p.eventRepo = &flakyRepo{EventStore: r.repo, existsErr: down}

		if _, err := r.p.Handle(context.Background(), tevt("e1", "task.assigned")); !errors.Is(err, down) {
			t.Fatalf("err = %v", err)
		}
		wantState(t, r.repo, "e1", event.ReservationAbsent)
		if r.provider.sentCount() != 0 {
			t.Fatalf("sends = %d", r.provider.sentCount())
		}
	})
}

// hungLookup answers only when the context of the read ends.
type hungLookup struct{ EventStore }

func (hungLookup) Lookup(ctx context.Context, _ string) (event.ReservationState, error) {
	select {
	case <-ctx.Done():
		return event.ReservationAbsent, ctx.Err()
	case <-time.After(3 * lookupTimeout):
		return event.ReservationAbsent, errors.New("the duplicate read was never bounded")
	}
}

// The request has no deadline here, so only lookupTimeout can end the read.
func TestCriticalHungLookupStillSendsTheAlert(t *testing.T) {
	repo := event.NewInMemoryRepository()
	provider := &recordingProvider{}
	p := newPipelineWith(hungLookup{repo}, provider, []policy.Rule{criticalPRRule})

	start := time.Now()
	out, err := p.Handle(context.Background(), prEvent("c1"))
	took := time.Since(start)

	if err != nil || len(provider.sent) != 1 || out.DecisionState.Status != event.DecisionSent {
		t.Fatalf("err = %v, sends %d", err, len(provider.sent))
	}
	if took < lookupTimeout || took > lookupTimeout+3*time.Second {
		t.Fatalf("took %v, want about %v", took, lookupTimeout)
	}
	wantState(t, repo, "c1", event.ReservationDone)
}
