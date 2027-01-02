package pipeline

import (
	"context"
	"errors"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/budget"
	"github.com/agentpulse/notification-service/pkg/dedup"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// callLog is a Recorder that keeps every call in order.
type callLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *callLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, s)
}

func (l *callLog) Decided(class, status string) { l.add("decided " + class + " " + status) }
func (l *callLog) BudgetChecked(result string)  { l.add("budget " + result) }
func (l *callLog) InlineDelivered(ok bool) {
	if ok {
		l.add("inline sent")
		return
	}
	l.add("inline failed")
}

func (l *callLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.calls
	l.calls = nil
	return out
}

type errBudget struct{}

func (errBudget) Take(context.Context, string) (budget.Result, error) {
	return budget.Result{}, errors.New("redis is down")
}

func recorderPipeline(b budget.Budget, rec Recorder) (*Pipeline, *event.InMemoryRepository, *toggleProvider) {
	repo := event.NewInMemoryRepository()
	provider := &toggleProvider{}
	store := delivery.NewMemoryStore()
	p := New(policy.NewEngine([]policy.Rule{
		{Name: "security", Locked: true, When: policy.RuleCondition{Source: "github", EventType: "security_advisory"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "security"}},
	}), delivery.NewService(provider), repo, Config{DefaultEmailRecipients: []string{"ops@example.com"}}).
		WithOutbox(delivery.NewOutbox(store, delivery.Targets{Slack: []string{"https://hooks.slack.com/services/X"}},
			map[string][]string{"standard": {delivery.ChannelSlack}})).
		WithDeduper(dedup.NewMemoryDeduper(time.Hour)).WithBudget(b).WithRecorder(rec)
	return p, repo, provider
}

func want(t *testing.T, log *callLog, calls ...string) {
	t.Helper()
	if got := log.take(); !slices.Equal(got, calls) {
		t.Fatalf("recorder calls = %q, want %q", got, calls)
	}
}

func advisory(id string) event.Event {
	return event.Event{ID: id, Source: "github", EventType: "security_advisory", Repository: "octo/repo"}
}

func pull(id string, n int) event.Event {
	return event.Event{ID: id, Source: "github", EventType: "pull_request", Repository: "octo/repo-" + strconv.Itoa(n)}
}

func TestRecorderSeesDecisionsBudgetAndInlineSends(t *testing.T) {
	ctx := context.Background()
	log := &callLog{}
	p, _, provider := recorderPipeline(budget.NewMemoryBudget(1, time.Hour), log)

	if _, err := p.Handle(ctx, advisory("c1")); err != nil {
		t.Fatal(err)
	}
	// No budget call for a critical event.
	want(t, log, "inline sent", "decided critical sent")

	_, _ = p.Handle(ctx, pull("s1", 1))
	want(t, log, "budget allowed", "decided standard queued")
	_, _ = p.Handle(ctx, pull("s2", 2))
	want(t, log, "budget exceeded", "decided standard budget_exceeded")
	_, _ = p.Handle(ctx, pull("s3", 1))
	want(t, log, "decided standard merged")

	if _, err := p.Handle(ctx, pull("s1", 1)); !errors.Is(err, ErrDuplicateDelivery) {
		t.Fatalf("err = %v", err)
	}
	want(t, log) // a redelivery is not a decision

	provider.setFail(errors.New("smtp down"))
	if _, err := p.Handle(ctx, advisory("c2")); err == nil {
		t.Fatal("want a delivery error")
	}
	want(t, log, "inline failed") // a failed request returns no decision
}

func TestRecorderSeesAnUnavailableBudget(t *testing.T) {
	log := &callLog{}
	p, _, _ := recorderPipeline(errBudget{}, log)
	if _, err := p.Handle(context.Background(), pull("s1", 1)); err != nil {
		t.Fatal(err)
	}
	want(t, log, "budget unavailable", "decided standard queued")
}

// The sacred invariant: a critical event is delivered and stored the same with the recorder on
// and off, and the budget is never consulted for it.
func TestCriticalEventIsUnchangedByTheRecorder(t *testing.T) {
	run := func(rec Recorder) (event.Event, []event.Event, any) {
		p, repo, provider := recorderPipeline(budget.NewMemoryBudget(1, time.Hour), rec)
		out, err := p.Handle(context.Background(), advisory("c1"))
		if err != nil {
			t.Fatal(err)
		}
		stored, _ := eventtest.All(context.Background(), repo)
		for i := range stored {
			stored[i].CreatedAt = time.Time{}
		}
		out.CreatedAt = time.Time{}
		return out, stored, provider.sent
	}
	log := &callLog{}
	outOn, storedOn, sentOn := run(log)
	outOff, storedOff, sentOff := run(nil)
	if !reflect.DeepEqual(outOn, outOff) || !reflect.DeepEqual(storedOn, storedOff) || !reflect.DeepEqual(sentOn, sentOff) {
		t.Fatalf("recorder changed a critical event:\n%+v\n%+v", outOn, outOff)
	}
	want(t, log, "inline sent", "decided critical sent")
}

func TestRecorderSeesTenantDecisionsAndCriticalSends(t *testing.T) {
	r := newTenantRig(t)
	log := &callLog{}
	r.p.WithRecorder(log)
	r.withRules(criticalTenantRule())

	r.handle(t, tevt("t1", "task.assigned"))
	want(t, log, "budget allowed", "decided standard queued")

	crit := tevt("t2", "task.assigned")
	crit.Payload = map[string]any{"priority": "p1_critical"}
	r.handle(t, crit)
	want(t, log, "inline sent", "decided critical sent")

	r.provider.setFail(errors.New("smtp down"))
	bad := tevt("t3", "task.assigned")
	bad.Payload = map[string]any{"priority": "p1_critical", "taskId": "t3"}
	if _, err := r.p.Handle(context.Background(), bad); err == nil {
		t.Fatal("want an error")
	}
	want(t, log, "inline failed")
}

func TestRecorderSeesTheCriticalSlackMessage(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{{"sent", nil, "inline sent"}, {"failed", errors.New("slack down"), "inline failed"}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTenantRig(t)
			log := &callLog{}
			r.p.WithRecorder(log)
			r.withSlack(&fakeSlack{err: tc.err}, nil)
			r.withRules(criticalTenantRule())
			evt := tevt("t1", "task.assigned")
			evt.Payload = map[string]any{"priority": "p1_critical"}
			r.handle(t, evt)
			r.p.WaitBackground()
			calls := log.take()
			slices.Sort(calls)
			expected := []string{"decided critical sent", "inline sent", tc.want}
			slices.Sort(expected)
			if !slices.Equal(calls, expected) {
				t.Fatalf("calls = %q, want %q", calls, expected)
			}
		})
	}
}

func TestRecorderCountsACriticalSlackContactFailureAsFailed(t *testing.T) {
	r := newTenantRig(t)
	log := &callLog{}
	r.p.WithRecorder(log)
	slack := &fakeSlack{}
	r.withSlack(slack, nil)
	r.p.tenants.Contacts = slackContactsDown{r.contacts}
	r.withRules(criticalTenantRule())
	evt := tevt("t1", "task.assigned")
	evt.Payload = map[string]any{"priority": "p1_critical"}
	r.handle(t, evt)
	r.p.WaitBackground()

	calls := log.take()
	slices.Sort(calls)
	if expected := []string{"decided critical sent", "inline failed", "inline sent"}; !slices.Equal(calls, expected) {
		t.Fatalf("calls = %q, want %q", calls, expected)
	}
	if n := len(slack.requests()); n != 0 {
		t.Fatalf("slack was called %d times without an address", n)
	}
}

// slackContactsDown fails only the read of a Slack id.
type slackContactsDown struct{ TenantContacts }

func (c slackContactsDown) Address(ctx context.Context, tenantID, userID, channel string) (string, error) {
	if channel == channelSlack {
		return "", errors.New("contact store down")
	}
	return c.TenantContacts.Address(ctx, tenantID, userID, channel)
}

// The sacred invariant for tenant events: the recorder changes nothing about what a critical
// event sends or stores, and no budget is consulted.
func TestCriticalTenantEventIsUnchangedByTheRecorder(t *testing.T) {
	type outcome struct {
		out          event.Event
		stored       event.TenantDecision
		email, slack []notification.NotificationRequest
		budgetCalls  int
	}
	run := func(rec Recorder) outcome {
		r := newTenantRig(t)
		r.p.WithRecorder(rec)
		slack := &fakeSlack{}
		r.withSlack(slack, fakeSlackLinks{})
		// withSlack replaces the dependencies, so the fixed clock is set again.
		r.p.tenants.Now = func() time.Time { return tenantNow }
		r.withRules(criticalTenantRule())
		evt := tevt("t1", "task.assigned")
		evt.Payload = map[string]any{"priority": "p1_critical"}
		out := r.handle(t, evt)
		r.p.WaitBackground()
		return outcome{out: out, stored: r.stored(t, "t1"), email: r.provider.sent, slack: slack.requests(), budgetCalls: r.budget.callCount()}
	}
	log := &callLog{}
	on, off := run(log), run(nil)
	if !reflect.DeepEqual(on, off) {
		t.Fatalf("the recorder changed a critical tenant event:\n%+v\n%+v", on, off)
	}
	if len(on.email) != 1 || len(on.slack) != 1 || on.budgetCalls != 0 {
		t.Fatalf("email %d, slack %d, budget %d", len(on.email), len(on.slack), on.budgetCalls)
	}
	if calls := log.take(); len(calls) != 3 {
		t.Fatalf("the recorded run must have recorded: %q", calls)
	}
}
