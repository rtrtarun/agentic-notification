package policy

import (
	"reflect"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
)

func tenantEvent(eventType string, payload map[string]any) event.Event {
	return event.Event{ID: "n-1", Source: "taskify", EventType: eventType, Payload: payload}
}

func TestTenantMatch(t *testing.T) {
	evt := tenantEvent("task.blocked", map[string]any{
		"workspaceId": "ws-A", "priority": "p2_high", "isMentioned": true, "count": float64(3),
		"nested": map[string]any{"k": "v"},
	})
	cases := []struct {
		name string
		m    TenantMatch
		want bool
	}{
		{"empty entry matches all", TenantMatch{}, true},
		{"event type listed", TenantMatch{EventTypes: []string{"task.assigned", "task.blocked"}}, true},
		{"event type not listed", TenantMatch{EventTypes: []string{"task.assigned"}}, false},
		{"wildcard type", TenantMatch{EventTypes: []string{"task.*"}}, true},
		{"empty type matches nothing", TenantMatch{EventTypes: []string{""}}, false},
		{"payload equal", TenantMatch{PayloadMatch: map[string]any{"workspaceId": "ws-A", "priority": "p2_high"}}, true},
		{"every payload field must match", TenantMatch{PayloadMatch: map[string]any{"workspaceId": "ws-A", "priority": "p1_critical"}}, false},
		{"text keeps its case", TenantMatch{PayloadMatch: map[string]any{"workspaceId": "ws-a"}}, false},
		{"boolean", TenantMatch{PayloadMatch: map[string]any{"isMentioned": true}}, true},
		{"boolean is not text", TenantMatch{PayloadMatch: map[string]any{"isMentioned": "true"}}, false},
		{"number", TenantMatch{PayloadMatch: map[string]any{"count": float64(3)}}, true},
		{"integer kind", TenantMatch{PayloadMatch: map[string]any{"count": 3}}, true},
		{"number is not text", TenantMatch{PayloadMatch: map[string]any{"count": "3"}}, false},
		{"dotted path", TenantMatch{PayloadMatch: map[string]any{"nested.k": "v"}}, true},
		{"missing field", TenantMatch{PayloadMatch: map[string]any{"absent": "x"}}, false},
		{"type and payload both needed", TenantMatch{EventTypes: []string{"task.assigned"}, PayloadMatch: map[string]any{"workspaceId": "ws-A"}}, false},
	}
	for _, tc := range cases {
		if got := tc.m.Matches(evt); got != tc.want {
			t.Errorf("%s: Matches = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestHasCondition(t *testing.T) {
	no := []TenantMatch{
		{}, {EventTypes: []string{}}, {EventTypes: []string{"*"}}, {EventTypes: []string{"**"}}, {EventTypes: []string{"?*"}},
		{EventTypes: []string{""}}, {EventTypes: []string{"task.escalated", "*"}}, {PayloadMatch: map[string]any{}},
	}
	for _, m := range no {
		if m.HasCondition() {
			t.Errorf("%+v must count as having no condition", m)
		}
	}
	yes := []TenantMatch{
		{EventTypes: []string{"task.escalated"}}, {EventTypes: []string{"task.*"}},
		{PayloadMatch: map[string]any{"priority": "p1_critical"}},
		{EventTypes: []string{"*"}, PayloadMatch: map[string]any{"priority": "p1_critical"}},
	}
	for _, m := range yes {
		if !m.HasCondition() {
			t.Errorf("%+v has a condition", m)
		}
	}
}

func TestEvaluateTenantAnyEntryAndFirstRuleWins(t *testing.T) {
	e := NewEngine(DefaultRules())
	rules := []TenantRule{
		{Name: "mentions", MatchAny: []TenantMatch{
			{EventTypes: []string{"task.assigned"}},
			{EventTypes: []string{"task.comment_added"}, PayloadMatch: map[string]any{"isMentioned": true}},
		}, Channels: []string{"in_app", "email"}},
		{Name: "low", AttentionClass: event.AttentionBackground, MatchAny: []TenantMatch{{PayloadMatch: map[string]any{"priority": "p4_low"}}}, Channels: []string{"digest"}},
		{Name: "all", AttentionClass: event.AttentionStandard, MatchAny: []TenantMatch{{}}},
	}

	d, ok := e.EvaluateTenant(rules, tenantEvent("task.comment_added", map[string]any{"isMentioned": true, "priority": "p4_low"}))
	if !ok || d.MatchedRule != "mentions" || d.AttentionClass != event.AttentionStandard || !d.Adaptive || !reflect.DeepEqual(d.Channels, []string{"in_app", "email"}) {
		t.Fatalf("channel-only rule = %+v %v", d, ok)
	}
	d, _ = e.EvaluateTenant(rules, tenantEvent("task.updated", map[string]any{"priority": "p4_low"}))
	if d.MatchedRule != "low" || d.AttentionClass != event.AttentionBackground || d.Adaptive {
		t.Fatalf("explicit class must not be adaptive: %+v", d)
	}
	d, _ = e.EvaluateTenant(rules, tenantEvent("task.updated", nil))
	if d.MatchedRule != "all" {
		t.Fatalf("fall to the last rule: %+v", d)
	}
	if _, ok := e.EvaluateTenant(rules[:2], tenantEvent("task.updated", nil)); ok {
		t.Fatal("nothing matches: the caller applies the default")
	}
	if _, ok := e.EvaluateTenant(nil, tenantEvent("task.updated", nil)); ok {
		t.Fatal("no rules: no match")
	}
}

func TestEvaluateTenantCriticalDropsChannelsAndKeepsBypass(t *testing.T) {
	e := NewEngine(nil)
	r := TenantRule{Name: "crit", AttentionClass: event.AttentionCritical, BypassDigest: true,
		MatchAny: []TenantMatch{{PayloadMatch: map[string]any{"priority": "p1_critical"}}}, Channels: []string{"slack"}}
	d, ok := e.EvaluateTenant([]TenantRule{r}, tenantEvent("task.created", map[string]any{"priority": "p1_critical"}))
	if !ok || d.AttentionClass != event.AttentionCritical || d.Channels != nil || d.Adaptive || !d.BypassDigest {
		t.Fatalf("decision = %+v %v", d, ok)
	}
}

// The sacred invariant: only a rule makes an event critical.
func TestHintsNeverMakeATenantEventCritical(t *testing.T) {
	e := NewEngine(DefaultRules())
	rules := []TenantRule{{Name: "bypass", BypassDigest: true, MatchAny: []TenantMatch{{}}}}
	evt := tenantEvent("task.created", map[string]any{"priorityHint": "critical", "bypassDigest": true})
	d, _ := e.EvaluateTenant(rules, evt)
	if d.AttentionClass == event.AttentionCritical {
		t.Fatalf("a hint or bypassDigest made the event critical: %+v", d)
	}
}

func TestStoredCatchAllCriticalRuleNeverMatches(t *testing.T) {
	e := NewEngine(nil)
	bad := TenantRule{Name: "bad", AttentionClass: event.AttentionCritical, MatchAny: []TenantMatch{{}, {EventTypes: []string{"*"}}}}
	if _, ok := e.EvaluateTenant([]TenantRule{bad}, tenantEvent("task.created", nil)); ok {
		t.Fatal("a critical rule with no condition must never match")
	}
}

func TestLockedCriticalRuleRunsBeforeTenantRules(t *testing.T) {
	e := NewEngine(DefaultRules())
	shadow := TenantRule{Name: "shadow", AttentionClass: event.AttentionBackground, MatchAny: []TenantMatch{{}}, Channels: []string{"digest"}}
	evt := event.Event{ID: "n-2", Source: "github", EventType: "security_advisory"}
	d, ok := e.EvaluateTenant([]TenantRule{shadow}, evt)
	if !ok || d.AttentionClass != event.AttentionCritical || d.MatchedRule != "github-security-advisory" || d.Channels != nil {
		t.Fatalf("a tenant rule shadowed a locked critical rule: %+v", d)
	}
}

func TestOnlyLockedCriticalWorkspaceRulesApplyToTenants(t *testing.T) {
	e := NewEngine([]Rule{
		{Name: "unlocked-critical", When: RuleCondition{Source: "taskify"}, Then: RuleOutcome{AttentionClass: event.AttentionCritical}},
		{Name: "locked-standard", Locked: true, When: RuleCondition{Source: "taskify"}, Then: RuleOutcome{AttentionClass: event.AttentionStandard}},
		{Name: "locked-disabled", Locked: true, Disabled: true, When: RuleCondition{Source: "taskify"}, Then: RuleOutcome{AttentionClass: event.AttentionCritical}},
	})
	if d, ok := e.EvaluateTenant(nil, tenantEvent("task.created", nil)); ok {
		t.Fatalf("workspace rule applied to a tenant event: %+v", d)
	}
}
