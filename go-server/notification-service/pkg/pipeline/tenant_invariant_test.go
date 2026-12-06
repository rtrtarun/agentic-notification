package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/preferences"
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
