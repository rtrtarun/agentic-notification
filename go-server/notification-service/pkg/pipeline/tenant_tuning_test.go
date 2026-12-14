package pipeline

import (
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/event"
)

// withTuning gives the rig's tenant events a snapshot of approved adjustments.
func (r *tenantRig) withTuning(adj ...attention.Adjustment) {
	tn := attention.NewTuning(time.Hour)
	tn.Set(1, adj)
	r.p.WithTenants(Tenants{Rules: r.rules, Preferences: r.prefs, Contacts: r.contacts, EmailConfigured: true, Tuning: tn})
}

func acmeAdjustment(delta int) attention.Adjustment {
	return attention.Adjustment{TenantID: "acme", Source: "taskify", EventType: "task.assigned", Delta: delta, Version: 1, Summary: "approved by the app's admin"}
}

// TestTenantCriticalIsUntouchedByAnApprovedAdjustment is the sacred invariant for learned
// adjustments: whatever delta is approved for a tenant's event type, a critical event of that type
// stays critical, is delivered inline, never reaches layer 2 and carries no trace of the adjustment.
func TestTenantCriticalIsUntouchedByAnApprovedAdjustment(t *testing.T) {
	for name, delta := range map[string]int{"-20": -20, "+20": 20, "huge": 1_000_000, "huge negative": -1_000_000} {
		t.Run(name, func(t *testing.T) {
			r := newTenantRig(t)
			r.withRules(criticalTenantRule())
			r.p.WithClassifier(r.model)
			r.withTuning(acmeAdjustment(delta))

			out := r.handle(t, criticalTenantEvent("crit-1"))
			if out.AttentionClass != event.AttentionCritical || out.DecisionState.Status != event.DecisionSent || !out.InApp {
				t.Fatalf("decision = %s/%s inApp=%v", out.AttentionClass, out.DecisionState.Status, out.InApp)
			}
			if len(r.provider.sent) != 1 {
				t.Fatalf("%d inline sends, want 1", len(r.provider.sent))
			}
			if r.model.callCount() != 0 {
				t.Error("the classifier saw a critical tenant event")
			}
			if out.DecisionState.ModelVersion != "" || strings.Contains(out.DecisionState.Reason, "learned adjustment") || strings.Contains(out.DecisionState.Reason, "attention") {
				t.Errorf("a critical event carries layer 2 output: model %q, reason %q", out.DecisionState.ModelVersion, out.DecisionState.Reason)
			}
			if d := r.stored(t, "crit-1"); d.AttentionClass != event.AttentionCritical || d.Status != event.DecisionSent {
				t.Errorf("stored = %+v", d)
			}
		})
	}
}

func TestTenantStandardEventsMeetOnlyTheirOwnTenantsAdjustment(t *testing.T) {
	r := newTenantRig(t)
	r.withTuning(acmeAdjustment(-20))

	shifted := r.handle(t, tevt("s1", "task.assigned"))
	if shifted.AttentionClass != event.AttentionBackground || shifted.DecisionState.Status != event.DecisionDigest {
		t.Fatalf("acme's standard event = %s/%s, want background held for the digest", shifted.AttentionClass, shifted.DecisionState.Status)
	}
	if shifted.DecisionState.ModelVersion != "heuristic-v1+tuned-1" || !strings.Contains(shifted.DecisionState.Reason, "learned adjustment -20") {
		t.Errorf("model %q, reason %q", shifted.DecisionState.ModelVersion, shifted.DecisionState.Reason)
	}

	other := tevt("s2", "task.assigned")
	other.TenantID = "globex"
	unchanged := r.handle(t, other)
	if unchanged.AttentionClass != event.AttentionStandard || unchanged.DecisionState.ModelVersion != attention.ModelHeuristic || strings.Contains(unchanged.DecisionState.Reason, "learned adjustment") {
		t.Fatalf("another tenant's event = %s, model %q, reason %q", unchanged.AttentionClass, unchanged.DecisionState.ModelVersion, unchanged.DecisionState.Reason)
	}

	sameTenantOtherType := r.handle(t, tevt("s3", "task.commented"))
	if sameTenantOtherType.AttentionClass != event.AttentionStandard || sameTenantOtherType.DecisionState.ModelVersion != attention.ModelHeuristic {
		t.Fatalf("another event type = %s, model %q", sameTenantOtherType.AttentionClass, sameTenantOtherType.DecisionState.ModelVersion)
	}
}

func TestAPositiveTenantAdjustmentNeverPromotesAStandardEventToCritical(t *testing.T) {
	r := newTenantRig(t)
	r.withTuning(acmeAdjustment(20))
	out := r.handle(t, tevt("p1", "task.assigned"))
	if out.AttentionClass != event.AttentionStandard || out.AttentionClass == event.AttentionCritical || out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("+20 = %s/%s, want standard and queued", out.AttentionClass, out.DecisionState.Status)
	}
	if len(r.provider.sent) != 0 {
		t.Error("a standard event was sent inline")
	}
	if out.DecisionState.ModelVersion != "heuristic-v1+tuned-1" {
		t.Errorf("model = %q", out.DecisionState.ModelVersion)
	}
}
