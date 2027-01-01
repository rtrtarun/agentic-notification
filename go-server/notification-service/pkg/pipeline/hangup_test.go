package pipeline

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// hangingNovu stays silent until the caller has hung up, then fails like a client that gave up.
// It reports the send context's error when the delivery was tied to the caller.
type hangingNovu struct {
	caller  context.Context
	entered chan struct{}
}

func (h hangingNovu) Send(ctx context.Context, _ notification.NotificationRequest) error {
	close(h.entered)
	select {
	case <-h.caller.Done():
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("novu could not be reached")
}

func (hangingNovu) Name() string { return "novu" }

// hangUp cancels the request once the primary provider holds it.
func hangUp() (context.Context, hangingNovu) {
	ctx, cancel := context.WithCancel(context.Background())
	novu := hangingNovu{caller: ctx, entered: make(chan struct{})}
	go func() {
		defer cancel()
		select {
		case <-novu.entered:
		case <-time.After(testWait):
		}
	}()
	return ctx, novu
}

// liveOutbox refuses a cancelled context, like a database.
type liveOutbox struct{ Outbox }

func (o liveOutbox) RecordDirect(ctx context.Context, m delivery.Message, channels string, sendErr error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.Outbox.RecordDirect(ctx, m, channels, sendErr)
}

func TestCriticalEmailFallsBackWhenTheCallerHangsUp(t *testing.T) {
	ctx, novu := hangUp()
	smtp := &liveProvider{}
	repo := event.NewInMemoryRepository()
	store := delivery.NewMemoryStore()
	p := newPipelineWith(repo, delivery.NewFallbackProvider(novu, smtp), []policy.Rule{criticalPRRule}).
		WithOutbox(liveOutbox{delivery.NewOutbox(store, delivery.Targets{}, nil)})

	if _, err := p.Handle(ctx, prEvent("c1")); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("the caller never hung up")
	}
	if len(smtp.sent) != 1 {
		t.Fatalf("smtp sends = %d, want 1", len(smtp.sent))
	}
	if got := stored(t, repo, "c1").DecisionState.Status; got != event.DecisionSent {
		t.Fatalf("status = %s", got)
	}
	wantState(t, repo, "c1", event.ReservationDone)
	if list := jobs(t, store); len(list) != 1 || !list[0].Direct {
		t.Fatalf("delivery log = %+v", list)
	}
}

func TestTenantCriticalEmailFallsBackWhenTheCallerHangsUp(t *testing.T) {
	ctx, novu := hangUp()
	smtp := &liveProvider{}
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	r.p.deliverySvc = delivery.NewService(delivery.NewFallbackProvider(novu, smtp))

	if _, err := r.p.Handle(ctx, criticalTenantEvent("tc1")); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if ctx.Err() == nil || len(smtp.sent) != 1 {
		t.Fatalf("caller %v, smtp sends = %d", ctx.Err(), len(smtp.sent))
	}
	wantState(t, r.repo, "tc1", event.ReservationDone)
}

// blockingProvider hangs until its context ends.
type blockingProvider struct{}

func (blockingProvider) Send(ctx context.Context, _ notification.NotificationRequest) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(testWait):
		return errors.New("the send was never bounded")
	}
}

func (blockingProvider) Name() string { return "blocking" }

func TestCriticalDeliveryDeadlineBoundsAHangingProvider(t *testing.T) {
	repo := event.NewInMemoryRepository()
	store := delivery.NewMemoryStore()
	p := newPipelineWith(repo, blockingProvider{}, []policy.Rule{criticalPRRule}).
		WithOutbox(liveOutbox{delivery.NewOutbox(store, delivery.Targets{}, nil)})
	p.criticalTimeout = 20 * time.Millisecond

	if _, err := p.Handle(context.Background(), prEvent("c1")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the delivery deadline", err)
	}
	wantState(t, repo, "c1", event.ReservationAbsent)
	if list := jobs(t, store); len(list) != 1 {
		t.Fatalf("a timed out send must still be logged: %+v", list)
	}
}

type requestKey struct{}

// expiringReserve holds the reservation until the request's deadline has passed.
type expiringReserve struct {
	EventStore
	request context.Context
}

func (e expiringReserve) Reserve(ctx context.Context, evt event.Event, lease time.Duration) error {
	<-e.request.Done()
	return e.EventStore.Reserve(ctx, evt, lease)
}

// contextProvider records what the send context looked like.
type contextProvider struct {
	err      error
	value    any
	left     time.Duration
	deadline bool
}

func (c *contextProvider) Send(ctx context.Context, _ notification.NotificationRequest) error {
	c.err, c.value = ctx.Err(), ctx.Value(requestKey{})
	var at time.Time
	at, c.deadline = ctx.Deadline()
	c.left = time.Until(at)
	return nil
}

func (*contextProvider) Name() string { return "context" }

func TestCriticalSendKeepsRequestValuesNotItsDeadline(t *testing.T) {
	if criticalDeliveryTimeout >= criticalLease {
		t.Fatalf("delivery timeout %s must be shorter than the lease %s", criticalDeliveryTimeout, criticalLease)
	}
	valued := context.WithValue(context.Background(), requestKey{}, "req-1")
	ctx, cancel := context.WithTimeout(valued, 100*time.Millisecond)
	defer cancel()
	provider := &contextProvider{}
	repo := event.NewInMemoryRepository()
	p := newPipelineWith(expiringReserve{EventStore: repo, request: ctx}, provider, []policy.Rule{criticalPRRule})

	if _, err := p.Handle(ctx, prEvent("c1")); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if provider.err != nil || provider.value != "req-1" {
		t.Fatalf("send context: err %v, value %v", provider.err, provider.value)
	}
	// The slack covers a slow test machine between making the deadline and reading it.
	if !provider.deadline || provider.left > criticalDeliveryTimeout || provider.left < criticalDeliveryTimeout-testWait {
		t.Fatalf("deadline %v, %s ahead; want about %s", provider.deadline, provider.left, criticalDeliveryTimeout)
	}
}

// A hanging SMTP, behind a Novu that failed, is still bounded by the critical deadline.
func TestCriticalFallbackBoundsAHangingSMTP(t *testing.T) {
	repo := event.NewInMemoryRepository()
	store := delivery.NewMemoryStore()
	novu := &emailStub{name: "novu", err: errors.New("novu down")}
	p := newPipelineWith(repo, delivery.NewFallbackProvider(novu, blockingProvider{}), []policy.Rule{criticalPRRule}).
		WithOutbox(liveOutbox{delivery.NewOutbox(store, delivery.Targets{}, nil)})
	p.criticalTimeout = 40 * time.Millisecond

	if _, err := p.Handle(context.Background(), prEvent("c2")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the delivery deadline", err)
	}
	wantState(t, repo, "c2", event.ReservationAbsent)
	if list := jobs(t, store); len(list) != 1 {
		t.Fatalf("a timed out send must still be logged: %+v", list)
	}
}
