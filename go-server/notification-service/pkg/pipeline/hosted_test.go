package pipeline

import (
	"context"
	"errors"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/dedup"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

const (
	hostedA = "~aaaaaaaaaaaaaaaaaaaaaaaaaa"
	hostedB = "~bbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// noOutbox fails the test when a hosted event goes to the deployment's outbox. Ids of the
// deployment's own events in these tests start with "d-".
type noOutbox struct {
	Outbox
	t *testing.T
}

func (o noOutbox) Enqueue(_ context.Context, m delivery.Message) (int, error) {
	if !strings.HasPrefix(m.EventID, "d-") {
		o.t.Errorf("hosted event %s went to the outbox", m.EventID)
	}
	return 1, nil
}

func (noOutbox) Routed(string) bool              { return true }
func (noOutbox) RoutedFor(string, []string) bool { return true }

// noModel fails the test if a hosted event reaches the deployment's model.
type noModel struct{ t *testing.T }

func (m noModel) Classify(context.Context, event.Event) (attention.Classification, error) {
	m.t.Fatal("a hosted event reached the deployment's model")
	return attention.Classification{}, nil
}

type hostedRig struct {
	p        *Pipeline
	repo     *event.InMemoryRepository
	provider *recordingProvider
	pub      *capturePublisher
}

func newHostedRig(t *testing.T) hostedRig {
	t.Helper()
	rules := []policy.Rule{
		// A rule of the deployment that comes before the locked rule and also matches it.
		{Name: "github-first", When: policy.RuleCondition{Source: "github", EventType: "security_*"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionStandard, Reason: "first"}},
		{Name: "star", When: policy.RuleCondition{Source: "github", EventType: "star"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionBackground, Reason: "social"}},
		{Name: "advisory", Locked: true, When: policy.RuleCondition{Source: "github", EventType: "security_advisory"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "vulnerability"}},
		{Name: "page-me", When: policy.RuleCondition{Source: "agent", EventType: "failed"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionStandard, Reason: "failure", Channels: []string{"slack"}}},
	}
	repo := event.NewInMemoryRepository()
	provider := &recordingProvider{}
	pub := &capturePublisher{}
	p := newPipelineWith(repo, provider, rules).
		WithDeduper(dedup.NewMemoryDeduper(time.Hour)).
		WithPublisher(pub).
		WithClassifier(noModel{t})
	p.outbox = noOutbox{t: t}
	return hostedRig{p: p, repo: repo, provider: provider, pub: pub}
}

func hostedEvt(id, tenant, source, eventType string) event.Event {
	return event.Event{ID: id, TenantID: tenant, Source: source, EventType: eventType, Repository: "acme/api",
		Payload: map[string]any{}}
}

func TestHostedEventsGoToTheInboxOnly(t *testing.T) {
	r := newHostedRig(t)
	ctx := context.Background()
	for _, c := range []struct {
		name, id, source, eventType, class, status string
		inApp                                      bool
	}{
		// The locked critical rule comes before the deployment's own order.
		{"locked critical", "h-1", "github", "security_advisory", event.AttentionCritical, event.DecisionSent, true},
		{"critical again", "h-2", "github", "security_advisory", event.AttentionCritical, event.DecisionSent, true},
		{"deployment rule", "h-3", "github", "star", event.AttentionBackground, event.DecisionDigest, false},
		{"rule with channels", "h-4", "agent", "failed", event.AttentionStandard, event.DecisionSent, true},
		{"repeat", "h-5", "agent", "failed", event.AttentionStandard, event.DecisionMerged, false},
	} {
		out, err := r.p.Handle(ctx, hostedEvt(c.id, hostedA, c.source, c.eventType))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if out.AttentionClass != c.class || out.DecisionState.Status != c.status || out.InApp != c.inApp {
			t.Errorf("%s: class %s, status %s, inApp %v; want %s, %s, %v", c.name,
				out.AttentionClass, out.DecisionState.Status, out.InApp, c.class, c.status, c.inApp)
		}
		if len(out.RouteChannels) != 0 {
			t.Errorf("%s: route channels %v, want none", c.name, out.RouteChannels)
		}
		if _, err := r.repo.Get(ctx, c.id); !errors.Is(err, event.ErrNotFound) {
			t.Errorf("%s: the deployment's own store reads the event (%v)", c.name, err)
		}
		if !inTenant(t, r.repo, hostedA, c.id) || inTenant(t, r.repo, hostedB, c.id) {
			t.Errorf("%s: not stored with tenant %s only", c.name, hostedA)
		}
	}
	if len(r.provider.sent) != 0 || len(r.pub.got) != 0 {
		t.Fatalf("sent %d, published %d; a hosted event must not reach the deployment's channels or stream",
			len(r.provider.sent), len(r.pub.got))
	}
	if own, err := eventtest.All(ctx, r.repo); err != nil || len(own) != 0 {
		t.Fatalf("the deployment's own list = %d events, %v; want none", len(own), err)
	}
	// A background event of a workspace stays out of the deployment's digest.
	if held, err := r.repo.Held(ctx, event.HeldCursor{}, time.Now().Add(time.Hour), 50); err != nil || len(held) != 0 {
		t.Fatalf("the deployment's digest holds %d hosted events, %v; want none", len(held), err)
	}
	if _, err := r.p.Handle(ctx, hostedEvt("h-1", hostedA, "github", "security_advisory")); !errors.Is(err, ErrDuplicateDelivery) {
		t.Fatalf("the same id again = %v, want ErrDuplicateDelivery", err)
	}
}

func TestHostedWorkspacesNeverShareADedupKey(t *testing.T) {
	r := newHostedRig(t)
	ctx := context.Background()
	a, err := r.p.Handle(ctx, hostedEvt("a-1", hostedA, "agent", "failed"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.p.Handle(ctx, hostedEvt("b-1", hostedB, "agent", "failed"))
	if err != nil {
		t.Fatal(err)
	}
	own, err := r.p.Handle(ctx, hostedEvt("d-1", event.DefaultTenant, "agent", "failed"))
	if err != nil {
		t.Fatal(err)
	}
	if a.DedupKey == b.DedupKey || a.DedupKey == own.DedupKey || a.ThreadID == b.ThreadID {
		t.Fatalf("keys %q, %q, %q; threads %q, %q: workspaces must not share them", a.DedupKey, b.DedupKey, own.DedupKey, a.ThreadID, b.ThreadID)
	}
	if b.DecisionState.Status != event.DecisionSent {
		t.Fatalf("the event of the second workspace = %s, want sent: it was merged into another workspace", b.DecisionState.Status)
	}
}

func TestTheHeuristicCanLowerButNeverRaiseAHostedEvent(t *testing.T) {
	r := newHostedRig(t)
	out, err := r.p.Handle(context.Background(), hostedEvt("c-1", hostedA, "agent", "ping"))
	if err != nil {
		t.Fatal(err)
	}
	if out.AttentionClass == event.AttentionCritical {
		t.Fatalf("no rule matched, yet the event became critical: %+v", out.DecisionState)
	}
}

func inTenant(t *testing.T, repo *event.InMemoryRepository, tenant, id string) bool {
	t.Helper()
	view, err := repo.ForTenant(tenant)
	if err != nil {
		t.Fatal(err)
	}
	_, err = view.Get(context.Background(), id)
	return err == nil
}
