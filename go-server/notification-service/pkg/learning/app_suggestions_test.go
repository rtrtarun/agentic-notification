package learning

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

type fakeTenantRules struct {
	byTenant map[string][]policy.TenantRule
	err      error
}

func (f *fakeTenantRules) List(_ context.Context, tenantID string) ([]policy.TenantRule, error) {
	return append([]policy.TenantRule(nil), f.byTenant[tenantID]...), f.err
}

type fakeCounter struct {
	counts map[string]map[feedback.SignalScope]feedback.SignalCounts
	err    error
	calls  int
}

func (f *fakeCounter) CountTenantSignals(_ context.Context, tenantID string, _ time.Time) (map[feedback.SignalScope]feedback.SignalCounts, error) {
	f.calls++
	return f.counts[tenantID], f.err
}

// appRig is the console tuner and the app suggestion service over the same repository, snapshot and clock.
type appRig struct {
	*tuneRig
	svc     *AppSuggestions
	tr      *fakeTenantRules
	counter *fakeCounter
}

func newAppRig(rules ...policy.Rule) *appRig {
	r := &appRig{tuneRig: newTuneRig(TunerConfig{}, rules...), tr: &fakeTenantRules{byTenant: map[string][]policy.TenantRule{}}, counter: &fakeCounter{}}
	r.tuner.WithApp(r.adj, r.tr)
	r.svc = NewAppSuggestions(r.adj, r.ru, r.tr, r.counter, r.tuner.RefreshSnapshot, AppSuggestionConfig{DefaultSource: "taskify"}).
		WithClock(func() time.Time { return r.clock }).WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	return r
}

func (r *appRig) in() SubmitInput {
	return SubmitInput{TenantID: "acme", EventType: "task.assigned", Delta: -20, SignalCount: 40, Rationale: "people dismiss these"}
}

func (r *appRig) submit(t *testing.T, in SubmitInput) AppSuggestion {
	t.Helper()
	s, err := r.svc.Submit(context.Background(), in)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	return s
}

func (r *appRig) decide(t *testing.T, tenantID, id, decision string) AppSuggestion {
	t.Helper()
	s, err := r.svc.Decide(context.Background(), tenantID, id, decision, "Asha (admin)")
	if err != nil {
		t.Fatalf("Decide %s: %v", decision, err)
	}
	return s
}

// score classifies a standard event of the tenant ("" is the console) with the snapshot in force.
func (r *appRig) score(t *testing.T, tenantID, eventType string) attention.Classification {
	t.Helper()
	c, err := attention.NewHeuristic().WithTuning(r.tuning).Classify(context.Background(), event.Event{
		ID: "e", Source: "taskify", EventType: eventType, TenantID: tenantID, AttentionClass: event.AttentionStandard, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSubmitValidates(t *testing.T) {
	r := newAppRig()
	long := strings.Repeat("x", MaxRationaleChars+1)
	cases := map[string]struct {
		edit func(*SubmitInput)
		want string
	}{
		"no tenant":            {func(i *SubmitInput) { i.TenantID = "" }, "tenantId"},
		"default tenant":       {func(i *SubmitInput) { i.TenantID = "DeFault" }, "reserved"},
		"bad source":           {func(i *SubmitInput) { i.Source = "Taskify" }, "source"},
		"no event type":        {func(i *SubmitInput) { i.EventType = "" }, "eventType"},
		"bad event type":       {func(i *SubmitInput) { i.EventType = "task assigned" }, "eventType"},
		"wildcard event type":  {func(i *SubmitInput) { i.EventType = "task.*" }, "eventType"},
		"zero delta":           {func(i *SubmitInput) { i.Delta = 0 }, "delta"},
		"delta too high":       {func(i *SubmitInput) { i.Delta = 21 }, "delta"},
		"delta too low":        {func(i *SubmitInput) { i.Delta = -21 }, "delta"},
		"negative signalCount": {func(i *SubmitInput) { i.SignalCount = -1 }, "signalCount"},
		"long rationale":       {func(i *SubmitInput) { i.Rationale = long }, "rationale"},
		"nul in rationale":     {func(i *SubmitInput) { i.Rationale = "a\x00b" }, "rationale"},
		"bell in rationale":    {func(i *SubmitInput) { i.Rationale = "a\x07b" }, "rationale"},
		"broken utf-8":         {func(i *SubmitInput) { i.Rationale = "a\xffb" }, "rationale"},
	}
	for name, c := range cases {
		in := r.in()
		c.edit(&in)
		_, err := r.svc.Submit(context.Background(), in)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one naming %q", name, err, c.want)
			continue
		}
		if !errors.Is(err, ErrInvalidSuggestion) && !errors.Is(err, tenant.ErrInvalid) {
			t.Errorf("%s: err = %v is not a validation error", name, err)
		}
		if strings.Contains(err.Error(), "people dismiss") || strings.Contains(err.Error(), "acme") {
			t.Errorf("%s: the message repeats a value: %v", name, err)
		}
	}
	if list, _ := r.adj.ListTenant(context.Background(), "acme", ""); len(list) != 0 {
		t.Fatalf("a refused request stored %+v", list)
	}
	ok := r.in()
	ok.Delta, ok.Rationale, ok.EventType = 20, "line one\nline two\ttabbed", "Task.Assigned"
	if _, err := r.svc.Submit(context.Background(), ok); err != nil {
		t.Fatalf("the bounds are inclusive and mixed-case event types are valid: %v", err)
	}
	if utf8.RuneCountInString(strings.Repeat("é", MaxRationaleChars)) != MaxRationaleChars {
		t.Fatal("the limit counts characters")
	}
	multi := r.in()
	multi.EventType, multi.Rationale = "task.other", strings.Repeat("é", MaxRationaleChars)
	if _, err := r.svc.Submit(context.Background(), multi); err != nil {
		t.Fatalf("1000 characters is allowed whatever their byte length: %v", err)
	}
}

func TestSubmitDefaultsTheSourceAndChangesNothingUntilApproved(t *testing.T) {
	r := newAppRig()
	before := r.score(t, "acme", "task.assigned")
	s := r.submit(t, r.in())
	if s.EventPattern.Source != "taskify" || s.Status != AppPendingApproval || s.Delta != -20 || s.TenantID != "acme" {
		t.Fatalf("suggestion = %+v", s)
	}
	if s.ClaimedEvidence.SignalCount != 40 || s.ClaimedEvidence.Rationale != "people dismiss these" || s.ClaimedEvidence.Note != ClaimedNote {
		t.Fatalf("claimed = %+v", s.ClaimedEvidence)
	}
	if s.DecidedBy != "" || s.DecidedAt != nil || s.CreatedAt != r.clock || s.CountedEvidence.WindowDays != 30 {
		t.Fatalf("suggestion = %+v", s)
	}
	if got := r.score(t, "acme", "task.assigned"); got.Score != before.Score || got.Model != before.Model {
		t.Fatalf("a pending suggestion changed the score: %+v -> %+v", before, got)
	}
	if err := r.tuner.RefreshSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.score(t, "acme", "task.assigned"); got.Score != before.Score {
		t.Fatalf("a refresh applied a pending suggestion: %+v", got)
	}
}

func TestSubmitTransitions(t *testing.T) {
	r := newAppRig()
	ctx := context.Background()
	first := r.submit(t, r.in())

	if again := r.submit(t, r.in()); again.ID != first.ID || !again.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("an identical repeat must return the same suggestion: %+v vs %+v", again, first)
	}
	if list, _ := r.svc.List(ctx, "acme", ""); len(list) != 1 {
		t.Fatalf("an identical repeat stored a second row: %d", len(list))
	}
	for name, edit := range map[string]func(*SubmitInput){
		"another delta":     func(i *SubmitInput) { i.Delta = -10 },
		"another rationale": func(i *SubmitInput) { i.Rationale = "other" },
		"another count":     func(i *SubmitInput) { i.SignalCount = 41 },
	} {
		in := r.in()
		edit(&in)
		if _, err := r.svc.Submit(ctx, in); !errors.Is(err, ErrSuggestionConflict) {
			t.Errorf("%s while pending: %v, want a conflict", name, err)
		}
	}
	// The event type is matched without case: the same suggestion.
	loud := r.in()
	loud.EventType = "TASK.Assigned"
	if got := r.submit(t, loud); got.ID != first.ID {
		t.Fatalf("event types are compared without case: %s vs %s", got.ID, first.ID)
	}

	r.decide(t, "acme", first.ID, DecisionApprove)
	if _, err := r.svc.Submit(ctx, r.in()); !errors.Is(err, ErrSuggestionConflict) || !strings.Contains(err.Error(), "retire it first") {
		t.Fatalf("submit while approved: %v", err)
	}
	r.decide(t, "acme", first.ID, DecisionRetire)
	r.clock = r.clock.Add(time.Hour)
	retired := r.in()
	retired.Delta, retired.Rationale = 5, "changed our mind"
	again := r.submit(t, retired)
	if again.ID != first.ID || again.Status != AppPendingApproval || again.Delta != 5 || again.ClaimedEvidence.Rationale != "changed our mind" || again.DecidedBy != "" || again.DecidedAt != nil {
		t.Fatalf("a retired suggestion is proposed again with the new values: %+v", again)
	}
	r.decide(t, "acme", first.ID, DecisionReject)
	rejected := r.in()
	rejected.Delta = -3
	if got := r.submit(t, rejected); got.Status != AppPendingApproval || got.Delta != -3 {
		t.Fatalf("a rejected suggestion is proposed again: %+v", got)
	}
}

func TestApprovingShiftsOnlyThatTenantsMatchingEventsAndRetiringUndoesIt(t *testing.T) {
	r := newAppRig(defaultRules()...)
	s := r.submit(t, r.in())
	r.clock = r.clock.Add(time.Minute)
	approved := r.decide(t, "acme", s.ID, DecisionApprove)
	if approved.Status != AppApproved || approved.DecidedBy != "Asha (admin)" || approved.DecidedAt == nil || !approved.DecidedAt.Equal(r.clock) {
		t.Fatalf("approved = %+v", approved)
	}
	stored, _ := r.adj.GetTenant(context.Background(), "acme", s.ID)
	if stored.Version != 1 || stored.ResolvedBy != "Asha (admin)" {
		t.Fatalf("stored = %+v", stored)
	}

	got := r.score(t, "acme", "task.assigned")
	if got.Score != 30 || got.Class != event.AttentionBackground || got.Model != "heuristic-v1+tuned-1" || !strings.Contains(strings.Join(got.Reasons, "|"), "learned adjustment -20") {
		t.Fatalf("acme's task.assigned = %+v", got)
	}
	if strings.Contains(strings.Join(got.Reasons, "|"), "dismiss") {
		t.Fatalf("the app's own words must not reach an event's reasons: %v", got.Reasons)
	}
	for name, tenantID := range map[string]string{"console": "", "default": "default", "another tenant": "globex"} {
		if c := r.score(t, tenantID, "task.assigned"); c.Score != 50 || c.Model != attention.ModelHeuristic {
			t.Errorf("%s event changed: %+v", name, c)
		}
	}
	if c := r.score(t, "acme", "task.commented"); c.Score != 50 {
		t.Errorf("another event type changed: %+v", c)
	}

	r.clock = r.clock.Add(time.Minute)
	r.decide(t, "acme", s.ID, DecisionRetire)
	if c := r.score(t, "acme", "task.assigned"); c.Score != 50 || c.Model != attention.ModelHeuristic {
		t.Fatalf("after retire the score is back: %+v", c)
	}
	retired, _ := r.adj.GetTenant(context.Background(), "acme", s.ID)
	if retired.Version != 2 || retired.Status != AdjustmentRetired {
		t.Fatalf("retired = %+v", retired)
	}
}

func TestTenantsHaveTheirOwnVersionsAndNeverShareAdjustments(t *testing.T) {
	r := newAppRig(defaultRules()...)
	ctx := context.Background()
	// The console's own adjustment for the same source and event type, approved through the tuner.
	consoleAdj := Adjustment{ID: AdjustmentID("taskify", "task.assigned", ""), Source: "taskify", EventType: "task.assigned", Delta: -8, Status: AdjustmentProposed,
		Evidence: TuneEvidence{Summary: "console evidence"}, CreatedAt: now, UpdatedAt: now}
	if err := r.adj.Save(ctx, consoleAdj); err != nil {
		t.Fatal(err)
	}
	if _, err := r.tuner.Approve(ctx, consoleAdj.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	a := r.submit(t, r.in())
	bIn := r.in()
	bIn.TenantID, bIn.Delta = "globex", 10
	b := r.submit(t, bIn)
	r.decide(t, "acme", a.ID, DecisionApprove)
	r.decide(t, "globex", b.ID, DecisionApprove)

	if c := r.score(t, "", "task.assigned"); c.Score != 42 || c.Model != "heuristic-v1+tuned-1" {
		t.Fatalf("the console event meets only the console adjustment: %+v", c)
	}
	if c := r.score(t, "acme", "task.assigned"); c.Score != 30 || c.Model != "heuristic-v1+tuned-1" {
		t.Fatalf("acme: %+v", c)
	}
	if c := r.score(t, "globex", "task.assigned"); c.Score != 60 || c.Model != "heuristic-v1+tuned-1" {
		t.Fatalf("globex: %+v", c)
	}
	// A second acme adjustment raises acme's version, not globex's or the console's.
	second := r.in()
	second.EventType, second.Delta = "task.commented", -5
	c := r.submit(t, second)
	r.decide(t, "acme", c.ID, DecisionApprove)
	if got := r.score(t, "acme", "task.commented"); got.Model != "heuristic-v1+tuned-2" {
		t.Fatalf("acme's second approval: %+v", got)
	}
	if got := r.score(t, "globex", "task.assigned"); got.Model != "heuristic-v1+tuned-1" {
		t.Fatalf("globex's label moved with acme's: %+v", got)
	}
	// The console list and version never see any of it.
	list, _ := r.tuner.List(ctx, "")
	if len(list) != 1 || list[0].ID != consoleAdj.ID {
		t.Fatalf("console list = %+v", list)
	}
	if v, _ := r.adj.MaxVersion(ctx); v != 1 {
		t.Fatalf("console version = %d", v)
	}
}

func TestAnApprovedPositiveShiftNeverMakesAnEventCritical(t *testing.T) {
	r := newAppRig(defaultRules()...)
	in := r.in()
	in.Delta = 20
	s := r.submit(t, in)
	r.decide(t, "acme", s.ID, DecisionApprove)

	c := r.score(t, "acme", "task.assigned")
	if c.Score != 70 || c.Class != event.AttentionStandard || c.Class == event.AttentionCritical {
		t.Fatalf("+20 on a standard event = %+v, want 70 and standard", c)
	}
	// Even a snapshot offset beyond the configured bound is clamped, and no classification is ever critical.
	r.tuning.Set(5, []attention.Adjustment{{TenantID: "acme", Source: "taskify", EventType: "task.assigned", Delta: 1000, Version: 5, Summary: "x"}})
	if c := r.score(t, "acme", "task.assigned"); c.Score != 100 || c.Class == event.AttentionCritical {
		t.Fatalf("a huge offset = %+v", c)
	}
	// A critical event is refused by the heuristic outright, adjustment or not.
	_, err := attention.NewHeuristic().WithTuning(r.tuning).Classify(context.Background(), event.Event{
		Source: "taskify", EventType: "task.assigned", TenantID: "acme", AttentionClass: event.AttentionCritical,
	})
	if !errors.Is(err, attention.ErrCritical) {
		t.Fatalf("a critical event reached the heuristic: %v", err)
	}
}

func TestProtectedScopesAreRefusedAtSubmitAndApprove(t *testing.T) {
	locked := policy.Rule{ID: "l", Name: "locked-security", Locked: true, When: policy.RuleCondition{Source: "taskify", EventType: "task.security"},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionStandard, Reason: "x"}}
	critical := policy.Rule{ID: "c", Name: "crit", When: policy.RuleCondition{Source: "taskify", EventType: "task.outage"},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "x"}}
	r := newAppRig(append(defaultRules(), locked, critical)...)
	r.tr.byTenant["acme"] = []policy.TenantRule{
		{ID: "t1", TenantID: "acme", Name: "esc", AttentionClass: event.AttentionCritical, MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.escalated"}}}},
		{ID: "t2", TenantID: "acme", Name: "wild", AttentionClass: event.AttentionCritical, MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.esc*"}}}},
		{ID: "t3", TenantID: "acme", Name: "urgent", AttentionClass: event.AttentionCritical,
			MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.assigned"}, PayloadMatch: map[string]any{"priority": "urgent"}}}},
		{ID: "t4", TenantID: "acme", Name: "quiet", AttentionClass: event.AttentionStandard, MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.muted"}}}},
	}
	for _, eventType := range []string{"task.security", "task.outage", "task.escalated", "task.esc2"} {
		in := r.in()
		in.EventType = eventType
		if _, err := r.svc.Submit(context.Background(), in); !errors.Is(err, ErrTuneGuardrail) {
			t.Errorf("%s: err = %v, want the guardrail", eventType, err)
		}
	}
	if list, _ := r.adj.ListTenant(context.Background(), "acme", ""); len(list) != 0 {
		t.Fatalf("a refused suggestion was stored: %+v", list)
	}
	// A critical entry that needs a payload value does not block; a non-critical rule never does.
	for _, eventType := range []string{"task.assigned", "task.muted"} {
		in := r.in()
		in.EventType = eventType
		if _, err := r.svc.Submit(context.Background(), in); err != nil {
			t.Errorf("%s: %v", eventType, err)
		}
	}
	// Another tenant has no such rule: the same event type is fine there.
	other := r.in()
	other.TenantID, other.EventType = "globex", "task.escalated"
	if _, err := r.svc.Submit(context.Background(), other); err != nil {
		t.Errorf("another tenant's rule must not block: %v", err)
	}

	// A rule made after the suggestion blocks the approval.
	s, _ := r.adj.GetTenant(context.Background(), "acme", TenantAdjustmentID("acme", "taskify", "task.muted"))
	r.tr.byTenant["acme"] = append(r.tr.byTenant["acme"], policy.TenantRule{ID: "t5", TenantID: "acme", Name: "all-muted", AttentionClass: event.AttentionCritical,
		MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.muted"}}}})
	if _, err := r.svc.Decide(context.Background(), "acme", s.ID, DecisionApprove, "Asha"); !errors.Is(err, ErrTuneGuardrail) {
		t.Fatalf("approve after a critical rule appeared: %v", err)
	}
	still, _ := r.adj.GetTenant(context.Background(), "acme", s.ID)
	if still.Status != AdjustmentProposed {
		t.Fatalf("a refused approval changed the status: %+v", still)
	}
}

func TestARefreshDropsAnAdjustmentWhoseScopeBecameProtected(t *testing.T) {
	r := newAppRig(defaultRules()...)
	s := r.submit(t, r.in())
	r.decide(t, "acme", s.ID, DecisionApprove)
	if c := r.score(t, "acme", "task.assigned"); c.Score != 30 {
		t.Fatalf("approved: %+v", c)
	}

	r.tr.byTenant["acme"] = []policy.TenantRule{{ID: "t", TenantID: "acme", Name: "all", AttentionClass: event.AttentionCritical, MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.assigned"}}}}}
	if err := r.tuner.RefreshSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c := r.score(t, "acme", "task.assigned"); c.Score != 50 {
		t.Fatalf("a tenant critical rule must drop the adjustment: %+v", c)
	}

	r.tr.byTenant["acme"] = nil
	if err := r.tuner.RefreshSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c := r.score(t, "acme", "task.assigned"); c.Score != 30 {
		t.Fatalf("back once the rule is gone: %+v", c)
	}

	r.ru.list = append(r.ru.list, policy.Rule{ID: "w", Name: "lock", Locked: true, When: policy.RuleCondition{Source: "taskify", EventType: "task.assigned"},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "x"}})
	if err := r.tuner.RefreshSnapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c := r.score(t, "acme", "task.assigned"); c.Score != 50 {
		t.Fatalf("a workspace locked rule must drop the adjustment: %+v", c)
	}
}

func TestARefreshThatCannotReadATenantsRulesScoresThatTenantWithoutLearning(t *testing.T) {
	r := newAppRig(defaultRules()...)
	a := r.submit(t, r.in())
	other := r.in()
	other.TenantID = "globex"
	b := r.submit(t, other)
	r.decide(t, "acme", a.ID, DecisionApprove)
	r.decide(t, "globex", b.ID, DecisionApprove)
	r.tr.err = errors.New("rules store is down")
	if err := r.tuner.RefreshSnapshot(context.Background()); err != nil {
		t.Fatalf("a rules failure must not fail the refresh: %v", err)
	}
	for _, tenantID := range []string{"acme", "globex"} {
		if c := r.score(t, tenantID, "task.assigned"); c.Score != 50 {
			t.Fatalf("%s without readable rules must score without learning: %+v", tenantID, c)
		}
	}
}

func TestDecisionsAreCheckedAndTenantScoped(t *testing.T) {
	r := newAppRig(defaultRules()...)
	ctx := context.Background()
	s := r.submit(t, r.in())

	for name, call := range map[string]func() error{
		"no tenant": func() error { _, err := r.svc.Decide(ctx, "", s.ID, DecisionApprove, "A"); return err },
		"default":   func() error { _, err := r.svc.Decide(ctx, "default", s.ID, DecisionApprove, "A"); return err },
		"decision":  func() error { _, err := r.svc.Decide(ctx, "acme", s.ID, "delete", "A"); return err },
		"no decider": func() error {
			_, err := r.svc.Decide(ctx, "acme", s.ID, DecisionApprove, "")
			return err
		},
		"long decider": func() error {
			_, err := r.svc.Decide(ctx, "acme", s.ID, DecisionApprove, strings.Repeat("a", MaxDecidedByChars+1))
			return err
		},
		"control in decider": func() error {
			_, err := r.svc.Decide(ctx, "acme", s.ID, DecisionApprove, "a\nb")
			return err
		},
	} {
		if err := call(); !errors.Is(err, ErrInvalidSuggestion) && !errors.Is(err, tenant.ErrInvalid) {
			t.Errorf("%s: %v, want a validation error", name, err)
		}
	}
	if _, err := r.svc.Decide(ctx, "acme", s.ID, DecisionApprove, strings.Repeat("a", MaxDecidedByChars)); err != nil {
		t.Fatalf("128 characters is allowed: %v", err)
	}
	if _, err := r.svc.Decide(ctx, "acme", s.ID, DecisionApprove, "A"); !errors.Is(err, ErrWrongState) {
		t.Fatalf("a second approve: %v", err)
	}
	if _, err := r.svc.Decide(ctx, "acme", s.ID, DecisionReject, "A"); !errors.Is(err, ErrWrongState) {
		t.Fatalf("reject an approved one: %v", err)
	}
	if _, err := r.svc.Decide(ctx, "globex", s.ID, DecisionRetire, "A"); !errors.Is(err, ErrAdjustmentNotFound) {
		t.Fatalf("another tenant's id: %v, want not found", err)
	}
	if _, err := r.svc.Decide(ctx, "acme", "nope", DecisionRetire, "A"); !errors.Is(err, ErrAdjustmentNotFound) {
		t.Fatalf("an unknown id: %v, want not found", err)
	}
	if _, err := r.svc.Decide(ctx, "acme", AdjustmentID("taskify", "task.assigned", ""), DecisionRetire, "A"); !errors.Is(err, ErrAdjustmentNotFound) {
		t.Fatalf("a console id: %v, want not found", err)
	}
	r.decide(t, "acme", s.ID, DecisionRetire)
	if _, err := r.svc.Decide(ctx, "acme", s.ID, DecisionRetire, "A"); !errors.Is(err, ErrWrongState) {
		t.Fatalf("retire a retired one: %v", err)
	}
	if _, err := r.svc.Decide(ctx, "acme", s.ID, DecisionApprove, "A"); !errors.Is(err, ErrWrongState) {
		t.Fatalf("approve a retired one: %v", err)
	}
}

func TestAnApprovalRefusedForADeltaBeyondTheBound(t *testing.T) {
	r := newAppRig(defaultRules()...)
	id := TenantAdjustmentID("acme", "taskify", "task.assigned")
	// A row written by something else, with a delta this service would never accept.
	if err := r.adj.SaveTenant(context.Background(), Adjustment{ID: id, TenantID: "acme", Source: "taskify", EventType: "task.assigned", Delta: 49, Status: AdjustmentProposed, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Decide(context.Background(), "acme", id, DecisionApprove, "A"); !errors.Is(err, ErrTuneGuardrail) {
		t.Fatalf("approve = %v, want the guardrail", err)
	}
}

func TestADecisionStandsWhenTheSnapshotCannotBeRefreshed(t *testing.T) {
	r := newAppRig(defaultRules()...)
	r.svc.refresh = func(context.Context) error { return errors.New("down") }
	s := r.submit(t, r.in())
	if got := r.decide(t, "acme", s.ID, DecisionApprove); got.Status != AppApproved {
		t.Fatalf("approved = %+v", got)
	}
	r.svc.refresh = nil
	r.decide(t, "acme", s.ID, DecisionRetire)
}

func TestListFiltersAndShowsCountedEvidenceBesideTheClaim(t *testing.T) {
	r := newAppRig(defaultRules()...)
	ctx := context.Background()
	r.counter.counts = map[string]map[feedback.SignalScope]feedback.SignalCounts{
		"acme": {feedback.NewSignalScope("taskify", "task.assigned"): {Positive: 2, Negative: 7, Snoozed: 1, Signals: 10, People: 3}},
	}
	a := r.submit(t, r.in())
	r.clock = r.clock.Add(time.Minute)
	second := r.in()
	second.EventType, second.Delta = "task.commented", 4
	b := r.submit(t, second)
	r.decide(t, "acme", b.ID, DecisionApprove)
	r.counter.calls = 0

	list, err := r.svc.List(ctx, "acme", "")
	if err != nil || len(list) != 2 || list[0].ID != b.ID || list[1].ID != a.ID {
		t.Fatalf("list = %+v %v, want newest first", list, err)
	}
	if r.counter.calls != 1 {
		t.Fatalf("counted evidence must be read once per list, not once per row: %d calls", r.counter.calls)
	}
	if got := list[1].CountedEvidence; got != (CountedEvidence{Positive: 2, Negative: 7, Snoozed: 1, Signals: 10, People: 3, WindowDays: 30}) {
		t.Fatalf("counted = %+v", got)
	}
	if list[1].ClaimedEvidence.SignalCount != 40 || list[0].CountedEvidence.Signals != 0 {
		t.Fatalf("claimed and counted must be separate: %+v", list)
	}
	for status, want := range map[string]string{AppPendingApproval: a.ID, AppApproved: b.ID} {
		got, err := r.svc.List(ctx, "acme", status)
		if err != nil || len(got) != 1 || got[0].ID != want || got[0].Status != status {
			t.Fatalf("%s = %+v %v", status, got, err)
		}
	}
	for _, status := range []string{AppRejected, AppRetired} {
		if got, err := r.svc.List(ctx, "acme", status); err != nil || got == nil || len(got) != 0 {
			t.Fatalf("%s = %#v %v, want an empty list", status, got, err)
		}
	}
	if _, err := r.svc.List(ctx, "acme", "proposed"); !errors.Is(err, ErrInvalidSuggestion) {
		t.Fatalf("a stored status name is not an app status: %v", err)
	}
	if _, err := r.svc.List(ctx, "default", ""); !errors.Is(err, tenant.ErrInvalid) {
		t.Fatalf("default: %v", err)
	}
	if other, _ := r.svc.List(ctx, "globex", ""); len(other) != 0 {
		t.Fatalf("another tenant sees %+v", other)
	}

	r.counter.err = errors.New("count failed")
	if _, err := r.svc.List(ctx, "acme", ""); err == nil {
		t.Fatal("a list must fail when the evidence cannot be counted")
	}
	// A submission or decision that already happened is not undone by a counting failure.
	if got := r.decide(t, "acme", a.ID, DecisionReject); got.Status != AppRejected || got.CountedEvidence.Signals != 0 {
		t.Fatalf("decision with no counts = %+v", got)
	}
}

func TestIdsAndScopeKeysNeverMeetTheConsoles(t *testing.T) {
	id := TenantAdjustmentID("acme", "Taskify", "Task.Assigned")
	if id != TenantAdjustmentID("acme", "taskify", "task.assigned") || id == TenantAdjustmentID("Acme", "taskify", "task.assigned") {
		t.Fatalf("ids ignore case of source and type, not of the tenant: %s", id)
	}
	if !regexp.MustCompile(`^ta-[0-9a-f]{24}$`).MatchString(id) {
		t.Fatalf("id = %q", id)
	}
	if id == TenantAdjustmentID("acme", "taskify", "task.assigned2") || id == TenantAdjustmentID("acme2", "taskify", "task.assigned") {
		t.Fatal("ids must differ by tenant and by pattern")
	}
	// The NUL separator keeps ("ab", "c") apart from ("a", "bc").
	if TenantAdjustmentID("ab", "c", "t") == TenantAdjustmentID("a", "bc", "t") {
		t.Fatal("ids must not depend on where one part ends")
	}

	key := TenantScopeKey("acme", "Taskify", "Task.Assigned")
	if key != "t\x1eacme\x1etaskify\x1ftask.assigned\x1f" {
		t.Fatalf("key = %q", key)
	}
	sources := []string{"github", "taskify", "t", "agent", "a.b-c_d", "0"}
	types := []string{"push", "task.assigned", "t", "x-y_z.9", "A", ""}
	repos := []string{"", "acme/api", "t", "o/r.name-1", "T"}
	for _, s := range sources {
		for _, e := range types {
			for _, repo := range repos {
				console := ScopeKey(s, e, repo)
				if strings.Contains(console, "\x1e") || strings.HasPrefix(console, "t\x1e") {
					t.Fatalf("console key %q can look like a tenant key", console)
				}
				if console == key || console == TenantScopeKey("t", s, e) {
					t.Fatalf("console key %q collides with a tenant key", console)
				}
				if len(AdjustmentID(s, e, repo)) != 16 || strings.HasPrefix(AdjustmentID(s, e, repo), "ta-") {
					t.Fatalf("console id %q can look like an app id", AdjustmentID(s, e, repo))
				}
			}
		}
	}
}
