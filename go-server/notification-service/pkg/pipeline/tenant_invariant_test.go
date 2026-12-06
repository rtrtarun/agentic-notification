package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/preferences"
	"github.com/agentpulse/notification-service/pkg/telemetry"
)

// criticalTenantEvent is an app event the tenant's critical rule matches.
func criticalTenantEvent(id string) event.Event {
	e := tevt(id, "task.assigned")
	e.Payload["priority"] = "p1_critical"
	return e
}

// TestTenantCriticalIsDeliveredInlineWhateverElseIsSet is the sacred invariant for app events:
// with every setting that could hold a critical event back switched on at once, it is still
// emailed inline, to that one person, before Handle returns.
func TestTenantCriticalIsDeliveredInlineWhateverElseIsSet(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	r.p.WithClassifier(r.model).WithAsyncAttention()
	// Mute everything, quiet hours covering now: Decide would hold or delay any non-critical event.
	r.prefs.adj = preferences.Adjustment{AttentionClass: event.AttentionBackground, Status: event.DecisionDigest, Reason: "muted *"}
	r.prefs.ok = true

	// An identical earlier event: same person, type, subject, title and body.
	earlier := tevt("earlier", "task.assigned")
	earlier.Title, earlier.Body = "Task crit", "Body of crit"
	earlier.Payload["taskId"] = "crit"
	r.handle(t, earlier)
	r.budget.refuse = true // the person's budget is now used up
	prefCalls, budgetCalls, contactCalls := r.prefs.callCount(), r.budget.callCount(), r.contacts.calls
	queuedBefore := len(r.outbox.queued)

	crit := criticalTenantEvent("crit-1")
	crit.Title, crit.Body = "Task crit", "Body of crit"
	crit.Payload["taskId"] = "crit"
	crit.Payload["bypassDigest"] = false
	crit.RequestedChannels = []string{"digest"}
	out := r.handle(t, crit)

	if out.AttentionClass != event.AttentionCritical || out.DecisionState.Status != event.DecisionSent || !out.InApp {
		t.Fatalf("decision = %s/%s inApp=%v", out.AttentionClass, out.DecisionState.Status, out.InApp)
	}
	if out.MergedInto != "" {
		t.Errorf("a critical event was merged into %s", out.MergedInto)
	}
	if out.AttentionPending {
		t.Error("a critical event must not wait for the async worker")
	}
	// One inline email, to this person's address only, never the workspace's channels.
	if len(r.provider.sent) != 1 {
		t.Fatalf("%d inline sends", len(r.provider.sent))
	}
	req := r.provider.sent[0]
	if len(req.EmailRecipients) != 1 || req.EmailRecipients[0] != tenantAddr {
		t.Errorf("recipients = %v", req.EmailRecipients)
	}
	if len(req.SlackWebhookURLs) != 0 || len(req.TeamsWebhookURLs) != 0 || len(req.SMSRecipients) != 0 {
		t.Errorf("a tenant critical event reached workspace channels: %+v", req)
	}
	if req.Title != "Task crit" || req.Message != "Body of crit" {
		t.Errorf("request = %q / %q", req.Title, req.Message)
	}
	// Nothing in layer 2 or the throttles was consulted for it.
	if r.model.callCount() != 0 {
		t.Error("the classifier saw a critical tenant event")
	}
	if r.prefs.callCount() != prefCalls || r.budget.callCount() != budgetCalls {
		t.Errorf("preferences (%d to %d) or budget (%d to %d) were consulted", prefCalls, r.prefs.callCount(), budgetCalls, r.budget.callCount())
	}
	if r.contacts.calls != contactCalls+1 {
		t.Errorf("the address is read once, at send time: %d reads", r.contacts.calls-contactCalls)
	}
	// Only a direct record, with the tenant; no queued job.
	if len(r.outbox.queued) != queuedBefore {
		t.Error("a critical event must not be queued")
	}
	if len(r.outbox.direct) != 1 || r.outbox.direct[0].TenantID != "acme" || r.outbox.direct[0].RecipientID != "u1" || r.outbox.direct[0].EventID != "crit-1" {
		t.Errorf("direct records = %+v", r.outbox.direct)
	}
	for _, j := range r.tenantJobs(t) {
		if j.EventID == "crit-1" {
			t.Errorf("critical event has a queued job: %+v", j)
		}
	}
	if d := r.stored(t, "crit-1"); d.AttentionClass != event.AttentionCritical || d.Status != event.DecisionSent {
		t.Errorf("stored = %+v", d)
	}
}

func TestTenantCriticalWithNoAddressIsInAppOnly(t *testing.T) {
	for name, setup := range map[string]func(*tenantRig){
		"no contact": func(r *tenantRig) { r.contacts.addr = nil },
		"no email provider": func(r *tenantRig) {
			r.p.WithTenants(Tenants{Rules: r.rules, Preferences: r.prefs, Contacts: r.contacts})
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTenantRig(t)
			r.withRules(criticalTenantRule())
			setup(r)
			out := r.handle(t, criticalTenantEvent("c1"))
			if out.AttentionClass != event.AttentionCritical || out.DecisionState.Status != event.DecisionSent || !out.InApp {
				t.Fatalf("decision = %s/%s inApp=%v", out.AttentionClass, out.DecisionState.Status, out.InApp)
			}
			if len(r.provider.sent) != 0 || len(r.outbox.direct) != 0 || len(r.tenantJobs(t)) != 0 {
				t.Fatal("with no address nothing is sent, logged or queued, and the workspace channels are not used instead")
			}
			if !strings.Contains(out.DecisionState.Reason, "in-app only") {
				t.Errorf("reason = %q", out.DecisionState.Reason)
			}
		})
	}
}

func TestTenantCriticalSendFailureStoresNothingForgetsDedupAndTheRetryDelivers(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	sendErr := errors.New("smtp: refused " + tenantAddr)
	r.provider.setFail(sendErr)

	_, err := r.p.Handle(context.Background(), criticalTenantEvent("c1"))
	if err == nil {
		t.Fatal("a failed inline send must fail the request so the caller retries")
	}
	if strings.Contains(err.Error(), tenantAddr) || !errors.Is(err, sendErr) {
		t.Fatalf("the error must hide the address (it reaches span logs) yet still unwrap: %v", err)
	}
	r.notStored(t, "c1")
	if len(r.outbox.direct) != 1 || r.outbox.directEr[0] == nil {
		t.Fatalf("the failed attempt must be logged as a failed direct delivery: %+v", r.outbox.direct)
	}
	// The dedup entry is gone: a standard event with the same key is not merged into a ghost.
	same := criticalTenantEvent("c1-same-content")
	same.Payload["priority"] = "p2"
	if out := r.handle(t, same); out.DecisionState.Status == event.DecisionMerged {
		t.Fatal("the failed critical event left a dedup entry behind")
	}
	r.provider.setFail(nil)
	out := r.handle(t, criticalTenantEvent("c1"))
	if out.DecisionState.Status != event.DecisionSent || r.provider.sentCount() != 1 {
		t.Fatalf("retry: %s, %d sends", out.DecisionState.Status, r.provider.sentCount())
	}
	r.stored(t, "c1")
}

func TestPriorityHintCriticalAloneStaysStandard(t *testing.T) {
	r := newTenantRig(t)
	evt := tevt("e1", "task.assigned")
	evt.Payload["priorityHint"] = "critical"
	out := r.handle(t, evt)
	if out.AttentionClass != event.AttentionStandard || len(r.provider.sent) != 0 {
		t.Fatalf("a hint is an input, never a verdict: %s, %d inline sends", out.AttentionClass, len(r.provider.sent))
	}
}

func TestBypassDigestNeverMakesAnEventCritical(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(policy.TenantRule{ID: "r", TenantID: "acme", Name: "b", BypassDigest: true,
		MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.assigned"}}}})
	evt := tevt("e1", "task.assigned")
	evt.Payload["bypassDigest"] = true
	out := r.handle(t, evt)
	if out.AttentionClass == event.AttentionCritical || len(r.provider.sent) != 0 {
		t.Fatalf("class = %s, %d inline sends", out.AttentionClass, len(r.provider.sent))
	}
}

func TestATenantRuleCannotShadowALockedWorkspaceCriticalRule(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(policy.TenantRule{ID: "r", TenantID: "acme", Name: "quiet-escalations", AttentionClass: event.AttentionBackground,
		MatchAny: []policy.TenantMatch{{EventTypes: []string{"task.escalated"}}}})
	out := r.handle(t, tevt("e1", "task.escalated"))
	if out.AttentionClass != event.AttentionCritical || len(r.provider.sent) != 1 {
		t.Fatalf("class = %s, %d inline sends", out.AttentionClass, len(r.provider.sent))
	}
}

func TestATenantCriticalRuleNeedsARealConditionSoItCannotMakeEverythingCritical(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(policy.TenantRule{ID: "r", TenantID: "acme", Name: "everything", AttentionClass: event.AttentionCritical,
		MatchAny: []policy.TenantMatch{{}}})
	if out := r.handle(t, tevt("e1", "task.assigned")); out.AttentionClass == event.AttentionCritical {
		t.Fatal("a critical rule with an empty condition must match nothing")
	}
}

func TestAnotherTenantsCriticalRuleDoesNotApply(t *testing.T) {
	r := newTenantRig(t)
	other := criticalTenantRule()
	other.TenantID = "globex"
	r.withRules(other)
	if out := r.handle(t, criticalTenantEvent("e1")); out.AttentionClass == event.AttentionCritical {
		t.Fatal("a rule of another tenant made this event critical")
	}
}

// A workspace (default tenant) critical event is delivered exactly as before: to the workspace's
// recipients, with no tenant branch in the way.
func TestWorkspaceCriticalStillGoesToWorkspaceChannels(t *testing.T) {
	r := newTenantRig(t)
	out := r.handle(t, event.Event{ID: "w1", Source: "github", EventType: "security_advisory", Repository: "o/r"})
	if out.AttentionClass != event.AttentionCritical || len(r.provider.sent) != 1 {
		t.Fatalf("class = %s, %d sends", out.AttentionClass, len(r.provider.sent))
	}
	if req := r.provider.sent[0]; len(req.EmailRecipients) != 1 || req.EmailRecipients[0] != "ops@workspace.example" || len(req.SlackWebhookURLs) != 1 {
		t.Errorf("request = %+v", req)
	}
	if len(r.outbox.direct) != 1 || r.outbox.direct[0].TenantID != "" {
		t.Errorf("direct = %+v", r.outbox.direct)
	}
}

// assertNoGhostDedup checks that a failed critical event left no dedup entry: an identical
// standard event is not merged into it.
func assertNoGhostDedup(t *testing.T, r *tenantRig) {
	t.Helper()
	same := criticalTenantEvent("same-content")
	same.Payload["priority"] = "p2"
	if out := r.handle(t, same); out.DecisionState.Status == event.DecisionMerged {
		t.Fatal("the failed critical event left a dedup entry behind")
	}
}

func TestTenantCriticalContactReadFailureFailsClosed(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	boom := errors.New("contacts down")
	r.contacts.err = boom

	if _, err := r.p.Handle(context.Background(), criticalTenantEvent("c1")); !errors.Is(err, boom) {
		t.Fatalf("a critical event whose address cannot be read must fail the request: %v", err)
	}
	if r.provider.sentCount() != 0 || len(r.tenantJobs(t)) != 0 {
		t.Fatal("nothing may be sent or queued when the address could not be read")
	}
	r.notStored(t, "c1")
	r.contacts.err = nil
	assertNoGhostDedup(t, r)

	out := r.handle(t, criticalTenantEvent("c1"))
	if out.DecisionState.Status != event.DecisionSent || r.provider.sentCount() != 1 {
		t.Fatalf("retry: %s, %d sends", out.DecisionState.Status, r.provider.sentCount())
	}
}

// TestTenantCriticalSaveFailureAfterSendRetriesAndSendsAgain pins the deliberate at-least-once
// behaviour: a critical event is emailed before it is stored, so a failed save is an error, the
// retry runs again and emails again. Losing a critical email is worse than sending it twice.
func TestTenantCriticalSaveFailureAfterSendRetriesAndSendsAgain(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	r.p.eventRepo = failingSaveRepo{r.repo}

	if _, err := r.p.Handle(context.Background(), criticalTenantEvent("c1")); err == nil {
		t.Fatal("expected the save error")
	}
	if r.provider.sentCount() != 1 {
		t.Fatalf("%d sends before the failed save, want exactly 1", r.provider.sentCount())
	}
	r.p.eventRepo = r.repo
	r.notStored(t, "c1")
	assertNoGhostDedup(t, r)

	out := r.handle(t, criticalTenantEvent("c1"))
	if out.DecisionState.Status != event.DecisionSent || r.provider.sentCount() != 2 {
		t.Fatalf("retry: %s, %d sends, want a second send", out.DecisionState.Status, r.provider.sentCount())
	}
	r.stored(t, "c1")
}

func TestTenantCriticalDedupStoreFailureFailsOpenAndStillDelivers(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	r.p.WithDeduper(erroringDeduper{})

	out := r.handle(t, criticalTenantEvent("c1"))
	if out.DecisionState.Status != event.DecisionSent || out.MergedInto != "" || !out.InApp {
		t.Fatalf("decision = %s merged into %q", out.DecisionState.Status, out.MergedInto)
	}
	if r.provider.sentCount() != 1 {
		t.Fatalf("%d inline sends, want 1", r.provider.sentCount())
	}
	r.stored(t, "c1")
}

// TestTenantSpansCarryNoTenantRuleNameOrSource: the rule name and the source are free text an
// app chooses, so they never reach exported spans of a tenant event. A workspace event still
// carries both.
func TestTenantSpansCarryNoTenantRuleNameOrSource(t *testing.T) {
	r := newTenantRig(t)
	rule := criticalTenantRule()
	rule.Name = "secret-rule-name"
	r.withRules(rule)
	out := &exportCapture{}
	r.p.WithTracer(telemetry.NewTracer(quiet).WithExporter(out))
	evt := criticalTenantEvent("c1")
	evt.Source = "secret-app-source"
	r.handle(t, evt)

	handleAttrs := func(spans []telemetry.SpanData) map[string]string {
		for _, s := range spans {
			if s.Name != "pipeline.Handle" {
				continue
			}
			got := map[string]string{}
			for _, a := range s.Attributes {
				got[a.Key] = a.Value
			}
			return got
		}
		t.Fatal("no pipeline.Handle span exported")
		return nil
	}
	for _, s := range out.spans {
		for _, a := range s.Attributes {
			if strings.Contains(a.Value, "secret-rule-name") || strings.Contains(a.Value, "secret-app-source") {
				t.Fatalf("tenant free text leaked into span %s: %+v", s.Name, a)
			}
		}
	}
	got := handleAttrs(out.spans)
	if _, ok := got[telemetry.AttrRuleName]; ok {
		t.Errorf("tenant span carries %s", telemetry.AttrRuleName)
	}
	if _, ok := got[telemetry.AttrEventSource]; ok {
		t.Errorf("tenant span carries %s", telemetry.AttrEventSource)
	}
	if got[telemetry.AttrAttentionClass] != event.AttentionCritical || got[telemetry.AttrDecisionStatus] != event.DecisionSent {
		t.Errorf("class and status must stay on the span: %v", got)
	}

	// Workspace behaviour is unchanged.
	ws := &exportCapture{}
	p, _ := tracedPipeline("")
	p.WithTracer(telemetry.NewTracer(quiet).WithExporter(ws))
	if _, err := p.Handle(context.Background(), noisy("w1")); err != nil {
		t.Fatal(err)
	}
	if _, ok := handleAttrs(ws.spans)[telemetry.AttrEventSource]; !ok {
		t.Error("a workspace span must still carry the source")
	}
}
