package pipeline

import (
	"bytes"
	"context"
	"errors"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/budget"
	"github.com/agentpulse/notification-service/pkg/dedup"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/overrides"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/preferences"
)

const (
	tenantAddr  = "ann@example.test"
	tenantOther = "bob@example.test"
)

var tenantNow = time.Date(2026, 12, 6, 23, 30, 0, 0, time.UTC)

// ---- fakes ----

type fakeTenantRules struct {
	rules []policy.TenantRule
	err   error
}

func (f *fakeTenantRules) List(_ context.Context, tenantID string) ([]policy.TenantRule, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []policy.TenantRule
	for _, r := range f.rules {
		if r.TenantID == tenantID {
			out = append(out, r)
		}
	}
	return out, nil
}

type fakeTenantPrefs struct {
	mu    sync.Mutex
	adj   preferences.Adjustment
	ok    bool
	err   error
	calls int
}

func (f *fakeTenantPrefs) DecideFor(_ context.Context, _, _ string, evt event.Event) (preferences.Adjustment, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if evt.AttentionClass == event.AttentionCritical {
		return preferences.Adjustment{}, false, nil
	}
	return f.adj, f.ok, f.err
}

func (f *fakeTenantPrefs) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// fakeContacts answers with one address per user; an empty map means nobody has a contact.
type fakeContacts struct {
	mu    sync.Mutex
	addr  map[string]string
	slack map[string]string // user -> Slack user id
	err   error
	calls int
}

func (f *fakeContacts) Address(_ context.Context, _, userID, channel string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	if channel == "slack" {
		return f.slack[userID], nil
	}
	if channel != "email" {
		return "", nil
	}
	return f.addr[userID], nil
}

// spyOutbox wraps the real outbox and records what the pipeline asks of it.
type spyOutbox struct {
	inner    *delivery.Outbox
	mu       sync.Mutex
	queued   []delivery.Message
	direct   []delivery.Message
	directEr []error
	enqErr   error
}

func (s *spyOutbox) Enqueue(ctx context.Context, m delivery.Message) (int, error) {
	s.mu.Lock()
	s.queued = append(s.queued, m)
	err := s.enqErr
	s.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return s.inner.Enqueue(ctx, m)
}
func (s *spyOutbox) Routed(c string) bool                { return s.inner.Routed(c) }
func (s *spyOutbox) RoutedFor(c string, o []string) bool { return s.inner.RoutedFor(c, o) }
func (s *spyOutbox) RecordDirect(ctx context.Context, m delivery.Message, ch string, err error) error {
	s.mu.Lock()
	s.direct = append(s.direct, m)
	s.directEr = append(s.directEr, err)
	s.mu.Unlock()
	return s.inner.RecordDirect(ctx, m, ch, err)
}

// toggleProvider records every request and fails while failWith is set.
type toggleProvider struct {
	mu       sync.Mutex
	sent     []notification.NotificationRequest
	failWith error
}

func (p *toggleProvider) Send(_ context.Context, req notification.NotificationRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failWith != nil {
		return p.failWith
	}
	p.sent = append(p.sent, req)
	return nil
}
func (p *toggleProvider) Name() string { return "recording" }
func (p *toggleProvider) setFail(err error) {
	p.mu.Lock()
	p.failWith = err
	p.mu.Unlock()
}
func (p *toggleProvider) sentCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sent)
}

// recordingModel is a classifier standing for a configured Ollama or Claude model. A tenant
// event must never reach it.
type recordingModel struct {
	mu    sync.Mutex
	calls int
}

func (m *recordingModel) Classify(context.Context, event.Event) (attention.Classification, error) {
	m.mu.Lock()
	m.calls++
	m.mu.Unlock()
	return attention.Classification{}, errors.New("a model must never see a tenant event")
}
func (m *recordingModel) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// tripPrefs and tripOverrides are the workspace's preferences and overrides: calling either for
// a tenant event is a failure.
type tripPrefs struct{ t *testing.T }

func (p tripPrefs) Decide(event.Event) (preferences.Adjustment, bool) {
	p.t.Error("workspace preferences were consulted for a tenant event")
	return preferences.Adjustment{AttentionClass: event.AttentionBackground, Status: event.DecisionDigest, Reason: "workspace"}, true
}

type tripOverrides struct{ t *testing.T }

func (o tripOverrides) Decide(event.Event) (overrides.Decision, bool) {
	o.t.Error("workspace overrides were consulted for a tenant event")
	return overrides.Decision{Mode: overrides.ModeNever, Reason: "workspace"}, true
}

// ---- rig ----

// tenantRig is a pipeline for tenant events with workspace targets for every channel, so a test
// can prove a tenant event never reaches them.
type tenantRig struct {
	p        *Pipeline
	repo     *event.InMemoryRepository
	provider *toggleProvider
	outbox   *spyOutbox
	store    *delivery.MemoryStore
	rules    *fakeTenantRules
	prefs    *fakeTenantPrefs
	contacts *fakeContacts
	budget   *spyBudget
	model    *recordingModel
	deduper  *dedup.MemoryDeduper
	logs     *bytes.Buffer
}

var workspaceTargets = delivery.Targets{
	Email: []string{"ops@workspace.example"}, Slack: []string{"https://hooks.slack.com/services/WORKSPACE"},
	SMS: []string{"+14155550100"},
}

func newTenantRig(t *testing.T) *tenantRig {
	t.Helper()
	provider := &toggleProvider{}
	repo := event.NewInMemoryRepository()
	store := delivery.NewMemoryStore()
	logs := &bytes.Buffer{}
	rig := &tenantRig{
		provider: provider, repo: repo, store: store, logs: logs,
		// The outbox and the pipeline share the fixed clock tenantNow, so a job's due time (and so
		// which jobs tenantJobs finds) never depends on the day the tests run.
		outbox: &spyOutbox{inner: delivery.NewOutbox(store, workspaceTargets, map[string][]string{"standard": {delivery.ChannelSlack, delivery.ChannelEmail}, "critical": {delivery.ChannelSlack}}).
			WithClock(func() time.Time { return tenantNow })},
		rules:    &fakeTenantRules{},
		prefs:    &fakeTenantPrefs{},
		contacts: &fakeContacts{addr: map[string]string{"u1": tenantAddr, "u2": tenantOther}},
		budget:   &spyBudget{},
		model:    &recordingModel{},
		deduper:  dedup.NewMemoryDeduper(time.Hour),
	}
	engine := policy.NewEngine([]policy.Rule{
		{Name: "workspace-security", Locked: true, When: policy.RuleCondition{Source: "github", EventType: "security_advisory"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "security"}},
		{Name: "workspace-escalations", Locked: true, When: policy.RuleCondition{Source: "taskify", EventType: "task.escalated"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "escalation"}},
		// An unlocked workspace rule that would demote everything from taskify: it must never apply.
		{Name: "workspace-demote", When: policy.RuleCondition{Source: "taskify"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionBackground, Reason: "workspace demote"}},
	})
	rig.p = New(engine, delivery.NewService(provider), repo, Config{
		DefaultEmailRecipients: []string{"ops@workspace.example"}, SlackWebhookURLs: []string{"https://hooks.slack.com/services/WORKSPACE"},
		SMSRecipients: []string{"+14155550100"},
	}).WithOutbox(rig.outbox).WithDeduper(rig.deduper).WithBudget(rig.budget).
		WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))).
		WithTenants(Tenants{Rules: rig.rules, Preferences: rig.prefs, Contacts: rig.contacts, EmailConfigured: true,
			Now: func() time.Time { return tenantNow }})
	return rig
}

func (r *tenantRig) handle(t *testing.T, evt event.Event) event.Event {
	t.Helper()
	out, err := r.p.Handle(context.Background(), evt)
	if err != nil {
		t.Fatalf("Handle(%s): %v", evt.ID, err)
	}
	return out
}

// tenantJobs returns every tenant job in the queue, due or not.
func (r *tenantRig) tenantJobs(t *testing.T) []delivery.Job {
	t.Helper()
	jobs, err := r.store.ClaimTenant(context.Background(), tenantNow.Add(100*time.Hour), time.Minute, 100)
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func (r *tenantRig) stored(t *testing.T, id string) event.TenantDecision {
	t.Helper()
	d, found, err := r.repo.TenantDecision(context.Background(), "acme", id)
	if err != nil || !found {
		t.Fatalf("event %s not stored: %v %v", id, found, err)
	}
	return d
}

func (r *tenantRig) notStored(t *testing.T, id string) {
	t.Helper()
	if _, found, _ := r.repo.TenantDecision(context.Background(), "acme", id); found {
		t.Fatalf("event %s was stored", id)
	}
}

func tevt(id, typ string) event.Event {
	return event.Event{
		ID: id, Source: "taskify", EventType: typ, TenantID: "acme", RecipientID: "u1", IdempotencyKey: "key-" + id,
		Title: "Task " + id, Body: "Body of " + id, Payload: map[string]any{"taskId": id},
	}
}

func criticalTenantRule() policy.TenantRule {
	return policy.TenantRule{
		ID: "r1", TenantID: "acme", Name: "p1-critical", AttentionClass: event.AttentionCritical,
		MatchAny: []policy.TenantMatch{{PayloadMatch: map[string]any{"priority": "p1_critical"}}},
	}
}

func (r *tenantRig) withRules(rules ...policy.TenantRule) { r.rules.rules = rules }

// ---- routing: one test per row ----

func TestRouteTenantStandardIsQueuedForEmailOnly(t *testing.T) {
	r := newTenantRig(t)
	out := r.handle(t, tevt("e1", "task.assigned"))
	if out.AttentionClass != event.AttentionStandard || out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("decision = %s/%s", out.AttentionClass, out.DecisionState.Status)
	}
	if !out.InApp {
		t.Error("in_app is allowed by default and must be marked")
	}
	jobs := r.tenantJobs(t)
	if len(jobs) != 1 || jobs[0].Channel != delivery.ChannelEmail || jobs[0].TenantID != "acme" || jobs[0].RecipientID != "u1" {
		t.Fatalf("jobs = %+v", jobs)
	}
	if !jobs[0].NextAttemptAt.Before(tenantNow.Add(24 * time.Hour)) {
		t.Errorf("an event outside quiet hours must be due now: %v", jobs[0].NextAttemptAt)
	}
	if r.provider.sentCount() != 0 {
		t.Error("a standard event is queued, never sent inline")
	}
	if r.budget.callCount() != 1 || r.budget.scopes[0] != budget.TenantScope("acme", "u1") {
		t.Errorf("budget scopes = %v", r.budget.scopes)
	}
}

func TestRouteTenantBackgroundRuleIsHeldForTheDigest(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(policy.TenantRule{ID: "r", TenantID: "acme", Name: "low", AttentionClass: event.AttentionBackground,
		MatchAny: []policy.TenantMatch{{EventTypes: []string{"p4_low"}}}})
	out := r.handle(t, tevt("e1", "p4_low"))
	if out.AttentionClass != event.AttentionBackground || out.DecisionState.Status != event.DecisionDigest || !out.InApp {
		t.Fatalf("decision = %s/%s inApp=%v", out.AttentionClass, out.DecisionState.Status, out.InApp)
	}
	if len(r.tenantJobs(t)) != 0 || r.budget.callCount() != 0 || r.prefs.callCount() != 0 {
		t.Error("a held background event sends nothing, spends nothing and reads no preferences")
	}
}

func TestRouteTenantOnlyDigestAllowedIsHeldWithoutInApp(t *testing.T) {
	for _, channels := range [][]string{{"digest"}} {
		r := newTenantRig(t)
		evt := tevt("e1", "task.assigned")
		evt.RequestedChannels = channels
		out := r.handle(t, evt)
		if out.DecisionState.Status != event.DecisionDigest || out.InApp || len(r.tenantJobs(t)) != 0 {
			t.Fatalf("digest-only: %s inApp=%v jobs=%d", out.DecisionState.Status, out.InApp, len(r.tenantJobs(t)))
		}
	}
	// A rule's channels that share nothing with the request leave nothing allowed.
	r := newTenantRig(t)
	r.withRules(policy.TenantRule{ID: "r", TenantID: "acme", Name: "narrow", Channels: []string{"slack"},
		MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.assigned"}}}})
	evt := tevt("e2", "task.assigned")
	evt.RequestedChannels = []string{"email"}
	out := r.handle(t, evt)
	if out.DecisionState.Status != event.DecisionDigest || out.InApp {
		t.Fatalf("empty intersection: %s inApp=%v", out.DecisionState.Status, out.InApp)
	}
}

func TestRouteTenantMuteHoldsEvenWithBypassDigest(t *testing.T) {
	for name, mutate := range map[string]func(*event.Event, *tenantRig){
		"plain":                func(*event.Event, *tenantRig) {},
		"bypassDigest payload": func(e *event.Event, _ *tenantRig) { e.Payload["bypassDigest"] = true },
		"bypassDigest rule": func(_ *event.Event, r *tenantRig) {
			r.withRules(policy.TenantRule{ID: "r", TenantID: "acme", Name: "b", BypassDigest: true,
				MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.*"}}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTenantRig(t)
			r.prefs.adj = preferences.Adjustment{AttentionClass: event.AttentionBackground, Status: event.DecisionDigest, Reason: "muted in this person's preferences"}
			r.prefs.ok = true
			evt := tevt("e1", "task.assigned")
			mutate(&evt, r)
			out := r.handle(t, evt)
			if out.DecisionState.Status != event.DecisionDigest || !out.InApp || len(r.tenantJobs(t)) != 0 || r.budget.callCount() != 0 {
				t.Fatalf("muted: %s inApp=%v jobs=%d budget=%d", out.DecisionState.Status, out.InApp, len(r.tenantJobs(t)), r.budget.callCount())
			}
		})
	}
}

func TestRouteTenantQuietHoursDelayTheEmailToTheEndOfTheWindow(t *testing.T) {
	r := newTenantRig(t)
	until := tenantNow.Add(3 * time.Hour)
	r.prefs.adj = preferences.Adjustment{AttentionClass: event.AttentionStandard, Status: event.DecisionDelayed, Reason: "quiet hours until 02:30 UTC", Until: until}
	r.prefs.ok = true
	out := r.handle(t, tevt("e1", "task.assigned"))
	if out.DecisionState.Status != event.DecisionDelayed || !out.InApp {
		t.Fatalf("decision = %s inApp=%v", out.DecisionState.Status, out.InApp)
	}
	if len(r.outbox.queued) != 1 || !r.outbox.queued[0].NotBefore.Equal(until) {
		t.Fatalf("queued = %+v", r.outbox.queued)
	}
	if due, _ := r.store.ClaimTenant(context.Background(), tenantNow, time.Minute, 10); len(due) != 0 {
		t.Fatal("the email must wait for the window to end")
	}
	if due, _ := r.store.ClaimTenant(context.Background(), until, time.Minute, 10); len(due) != 1 {
		t.Fatal("the email is due when the window ends")
	}
	if r.budget.callCount() != 0 {
		t.Error("the budget is not spent for a delayed event (and not re-checked at release)")
	}
}

func TestRouteTenantBudgetUsedUpHoldsButKeepsInApp(t *testing.T) {
	r := newTenantRig(t)
	r.budget.refuse = true
	out := r.handle(t, tevt("e1", "task.assigned"))
	if out.DecisionState.Status != event.DecisionBudgetExceeded || !out.InApp || len(r.tenantJobs(t)) != 0 {
		t.Fatalf("decision = %s inApp=%v jobs=%d", out.DecisionState.Status, out.InApp, len(r.tenantJobs(t)))
	}
}

func TestRouteTenantABudgetThatFailsLetsTheEventThrough(t *testing.T) {
	r := newTenantRig(t)
	r.budget.failure = errors.New("redis down")
	out := r.handle(t, tevt("e1", "task.assigned"))
	if out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("status = %s", out.DecisionState.Status)
	}
}

func TestRouteTenantInAppOnlyWhenEmailIsNotPossible(t *testing.T) {
	cases := map[string]func(*tenantRig, *event.Event){
		"no contact":        func(r *tenantRig, _ *event.Event) { r.contacts.addr = nil },
		"email not allowed": func(_ *tenantRig, e *event.Event) { e.RequestedChannels = []string{"in_app"} },
		"no email provider": func(r *tenantRig, _ *event.Event) {
			r.p.WithTenants(Tenants{Rules: r.rules, Preferences: r.prefs, Contacts: r.contacts})
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			r := newTenantRig(t)
			evt := tevt("e1", "task.assigned")
			setup(r, &evt)
			out := r.handle(t, evt)
			if out.DecisionState.Status != event.DecisionSent || !out.InApp || len(r.tenantJobs(t)) != 0 {
				t.Fatalf("%s: %s inApp=%v jobs=%d", name, out.DecisionState.Status, out.InApp, len(r.tenantJobs(t)))
			}
			if r.budget.callCount() != 0 {
				t.Error("in-app never counts against the budget")
			}
		})
	}
}

func TestRouteTenantSlackOrWebhookOnlyIsHeld(t *testing.T) {
	r := newTenantRig(t)
	evt := tevt("e1", "task.assigned")
	evt.RequestedChannels = []string{"slack", "webhook"}
	out := r.handle(t, evt)
	if out.DecisionState.Status != event.DecisionDigest || out.InApp || len(r.tenantJobs(t)) != 0 {
		t.Fatalf("decision = %s inApp=%v", out.DecisionState.Status, out.InApp)
	}
	if !strings.Contains(out.DecisionState.Reason, "webhook is not delivered") {
		t.Errorf("the reason must say why: %q", out.DecisionState.Reason)
	}
}

func TestRouteTenantRuleChannelsNarrowTheRequest(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(policy.TenantRule{ID: "r", TenantID: "acme", Name: "email-only", Channels: []string{"email"},
		MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.assigned"}}}})
	evt := tevt("e1", "task.assigned")
	evt.RequestedChannels = []string{"email", "in_app"}
	out := r.handle(t, evt)
	if out.DecisionState.Status != event.DecisionQueued || out.InApp {
		t.Fatalf("rule channels must drop in_app: %s inApp=%v", out.DecisionState.Status, out.InApp)
	}
}

func TestRouteTenantNeverUsesWorkspaceTargetsOrRoutes(t *testing.T) {
	r := newTenantRig(t)
	r.handle(t, tevt("e1", "task.assigned"))
	for _, j := range r.tenantJobs(t) {
		if j.Channel != delivery.ChannelEmail {
			t.Errorf("a tenant job went to %s", j.Channel)
		}
	}
	if len(r.outbox.queued) != 1 || len(r.outbox.queued[0].Channels) != 1 || r.outbox.queued[0].Channels[0] != delivery.ChannelEmail {
		t.Fatalf("queued = %+v", r.outbox.queued)
	}
	if r.provider.sentCount() != 0 {
		t.Error("nothing is sent inline for a standard event")
	}
}

func TestTenantDuplicateOfARecentEventIsMerged(t *testing.T) {
	r := newTenantRig(t)
	first := tevt("e1", "task.assigned")
	second := tevt("e2", "task.assigned")
	second.Payload["taskId"], second.Title, second.Body = "e1", first.Title, first.Body
	r.handle(t, first)
	out := r.handle(t, second)
	if out.DecisionState.Status != event.DecisionMerged || out.MergedInto != "e1" {
		t.Fatalf("decision = %s mergedInto=%s", out.DecisionState.Status, out.MergedInto)
	}
	if len(r.tenantJobs(t)) != 1 {
		t.Fatal("a merged event queues nothing")
	}
}

func TestTenantDuplicateIDIsRefusedWithoutDeliveringAgain(t *testing.T) {
	r := newTenantRig(t)
	r.handle(t, tevt("e1", "task.assigned"))
	if _, err := r.p.Handle(context.Background(), tevt("e1", "task.assigned")); !errors.Is(err, ErrDuplicateDelivery) {
		t.Fatalf("err = %v", err)
	}
	if len(r.tenantJobs(t)) != 1 {
		t.Fatal("a repeated key must not queue again")
	}
}

// ---- layer 2 and the workspace's own decisions ----

func TestTenantEventsUseTheHeuristicNeverAConfiguredModel(t *testing.T) {
	r := newTenantRig(t)
	r.p.WithClassifier(r.model)
	// "star" is social activity: the heuristic alone scores it background.
	out := r.handle(t, tevt("e1", "star"))
	if out.AttentionClass != event.AttentionBackground || out.DecisionState.ModelVersion != attention.ModelHeuristic {
		t.Fatalf("class = %s model = %q", out.AttentionClass, out.DecisionState.ModelVersion)
	}
	r.handle(t, tevt("e2", "task.assigned"))
	if r.model.callCount() != 0 {
		t.Fatalf("a configured model was called %d times for tenant events", r.model.callCount())
	}
}

func TestBypassDigestSkipsTheClassifierAndLiftsBackground(t *testing.T) {
	r := newTenantRig(t)
	evt := tevt("e1", "star")
	evt.Payload["bypassDigest"] = true
	out := r.handle(t, evt)
	if out.AttentionClass != event.AttentionStandard || out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("bypassDigest: %s/%s", out.AttentionClass, out.DecisionState.Status)
	}
	r.withRules(policy.TenantRule{ID: "r", TenantID: "acme", Name: "low", AttentionClass: event.AttentionBackground, BypassDigest: true,
		MatchAny: []policy.TenantMatch{{EventTypes: []string{"p4_low"}}}})
	out = r.handle(t, tevt("e2", "p4_low"))
	if out.AttentionClass != event.AttentionStandard {
		t.Fatalf("a rule's bypassDigest must lift background to standard, got %s", out.AttentionClass)
	}
}

func TestWorkspacePreferencesOverridesAndRulesNeverApplyToTenantEvents(t *testing.T) {
	r := newTenantRig(t)
	r.p.WithPreferences(tripPrefs{t}).WithOverrides(tripOverrides{t})
	out := r.handle(t, tevt("e1", "task.assigned"))
	if out.AttentionClass != event.AttentionStandard || out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("decision = %s/%s (the unlocked workspace rule demotes taskify events and must not apply)", out.AttentionClass, out.DecisionState.Status)
	}
}

func TestTenantEventsAreNeverDeferredToTheAsyncWorker(t *testing.T) {
	r := newTenantRig(t)
	r.p.WithAsyncAttention()
	out := r.handle(t, tevt("e1", "task.assigned"))
	if out.AttentionPending || out.DecisionState.Status != event.DecisionQueued || len(r.tenantJobs(t)) != 1 {
		t.Fatalf("pending=%v status=%s", out.AttentionPending, out.DecisionState.Status)
	}
}

func TestTenantEventsAreInvisibleToTheWorkspaceAndItsDigest(t *testing.T) {
	r := newTenantRig(t)
	r.budget.refuse = true
	r.handle(t, tevt("e1", "task.assigned")) // budget_exceeded: held
	r.withRules(policy.TenantRule{ID: "r", TenantID: "acme", Name: "low", AttentionClass: event.AttentionBackground,
		MatchAny: []policy.TenantMatch{{EventTypes: []string{"p4_low"}}}})
	r.handle(t, tevt("e2", "p4_low")) // digest: held
	if list, _ := eventtest.All(context.Background(), r.repo); len(list) != 0 {
		t.Fatalf("workspace List returned tenant events: %d", len(list))
	}
	r.repo.Save(context.Background(), event.Event{ID: "w1", Source: "github", EventType: "push", AttentionClass: "background",
		DecisionState: &event.DecisionState{Status: event.DecisionDigest}, Payload: map[string]any{}})
	if list, _ := eventtest.All(context.Background(), r.repo); len(list) != 1 || list[0].ID != "w1" {
		t.Fatalf("workspace List = %+v", list)
	}
}

func TestProcessPendingAndReleaseDelayedRefuseTenantEvents(t *testing.T) {
	r := newTenantRig(t)
	evt := tevt("e1", "task.assigned")
	evt.DecisionState = &event.DecisionState{Status: event.DecisionDelayed}
	if _, err := r.p.ProcessPending(context.Background(), evt); !errors.Is(err, ErrTenantEvent) {
		t.Errorf("ProcessPending = %v", err)
	}
	if _, changed, err := r.p.ReleaseDelayed(context.Background(), evt); !errors.Is(err, ErrTenantEvent) || changed {
		t.Errorf("ReleaseDelayed = %v %v", changed, err)
	}
}

// ---- two people ----

func TestBudgetsAndPreferencesAreKeptPerPerson(t *testing.T) {
	r := newTenantRig(t)
	r.p.WithBudget(budget.NewMemoryBudget(1, time.Hour))
	a := tevt("a1", "task.assigned")
	b := tevt("b1", "task.assigned")
	b.RecipientID = "u2"
	a2 := tevt("a2", "task.updated")
	a2.Payload["taskId"] = "other"
	if out := r.handle(t, a); out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("u1 first = %s", out.DecisionState.Status)
	}
	if out := r.handle(t, a2); out.DecisionState.Status != event.DecisionBudgetExceeded {
		t.Fatalf("u1 second = %s", out.DecisionState.Status)
	}
	if out := r.handle(t, b); out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("u2 first = %s: one person's budget must not use up another's", out.DecisionState.Status)
	}
	jobs := r.tenantJobs(t)
	if len(jobs) != 2 || jobs[0].RecipientID == jobs[1].RecipientID {
		t.Fatalf("jobs = %+v", jobs)
	}
}

// ---- failures ----

func TestTenantLookupFailuresAreErrorsAndStoreNothing(t *testing.T) {
	boom := errors.New("store down")
	cases := map[string]func(*tenantRig){
		"rules":       func(r *tenantRig) { r.rules.err = boom },
		"preferences": func(r *tenantRig) { r.prefs.err = boom },
		"contact":     func(r *tenantRig) { r.contacts.err = boom },
		"enqueue":     func(r *tenantRig) { r.outbox.enqErr = boom },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			r := newTenantRig(t)
			setup(r)
			if _, err := r.p.Handle(context.Background(), tevt("e1", "task.assigned")); !errors.Is(err, boom) {
				t.Fatalf("err = %v", err)
			}
			r.notStored(t, "e1")
			// The dedup entry was released, so the retry is not merged into a ghost.
			r.rules.err, r.prefs.err, r.contacts.err, r.outbox.enqErr = nil, nil, nil, nil
			if out := r.handle(t, tevt("e1", "task.assigned")); out.DecisionState.Status != event.DecisionQueued {
				t.Fatalf("retry status = %s", out.DecisionState.Status)
			}
		})
	}
}

func TestTenantRulesFailureNeverFallsBackToNoRules(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	r.rules.err = errors.New("db down")
	evt := tevt("e1", "task.assigned")
	evt.Payload["priority"] = "p1_critical"
	if _, err := r.p.Handle(context.Background(), evt); err == nil {
		t.Fatal("a critical tenant rule that cannot be read must fail the request, not demote the event")
	}
	if r.provider.sentCount() != 0 || len(r.tenantJobs(t)) != 0 {
		t.Fatal("nothing may be delivered when the rules could not be read")
	}
}

type failingSaveRepo struct{ EventStore }

func (failingSaveRepo) Save(context.Context, event.Event) error { return errors.New("disk full") }

// Complete is the save of a critical event, so it fails the same way.
func (failingSaveRepo) Complete(context.Context, event.Event) error { return errors.New("disk full") }

func TestTenantSaveFailureForgetsTheDedupEntry(t *testing.T) {
	r := newTenantRig(t)
	r.p.eventRepo = failingSaveRepo{r.repo}
	if _, err := r.p.Handle(context.Background(), tevt("e1", "task.assigned")); err == nil {
		t.Fatal("expected the save error")
	}
	r.p.eventRepo = r.repo
	if out := r.handle(t, tevt("e1", "task.assigned")); out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("retry = %s; the failed attempt must not leave a dedup entry", out.DecisionState.Status)
	}
}

func TestTenantEventWithoutWithTenantsIsRefused(t *testing.T) {
	p, _, _ := newTestPipeline(nil)
	if _, err := p.Handle(context.Background(), tevt("e1", "x")); !errors.Is(err, ErrTenantsNotConfigured) {
		t.Fatalf("err = %v", err)
	}
}

func TestTenantWithNoDependenciesStillDecides(t *testing.T) {
	p, repo, _ := newTestPipeline(nil)
	p.WithTenants(Tenants{})
	out, err := p.Handle(context.Background(), tevt("e1", "task.assigned"))
	if err != nil || out.DecisionState.Status != event.DecisionSent || !out.InApp {
		t.Fatalf("out = %+v err = %v", out.DecisionState, err)
	}
	if _, found, _ := repo.TenantDecision(context.Background(), "acme", "e1"); !found {
		t.Fatal("not stored")
	}
	crit := tevt("e2", "task.escalated")
	if out, err = p.Handle(context.Background(), crit); err != nil || out.AttentionClass != event.AttentionStandard {
		// no locked rule for taskify in this engine: standard
		t.Fatalf("out = %+v err = %v", out, err)
	}
}

// ---- logs carry no personal data ----

func TestTenantPipelineLogsCarryNoPersonalData(t *testing.T) {
	r := newTenantRig(t)
	r.budget.failure = errors.New("redis down")
	evt := tevt("e1", "task.assigned")
	evt.Title, evt.Body = "Confidential launch title", "Confidential launch body"
	r.handle(t, evt)
	crit := tevt("e2", "task.escalated")
	crit.Title, crit.Body = "Confidential outage title", "Confidential outage body"
	r.handle(t, crit)
	for _, secret := range []string{tenantAddr, "u1", "acme", "Confidential"} {
		if strings.Contains(r.logs.String(), secret) {
			t.Errorf("logs contain %q:\n%s", secret, r.logs.String())
		}
	}
	if !strings.Contains(r.logs.String(), "tenant event decided") {
		t.Error("expected the decision line")
	}
}
