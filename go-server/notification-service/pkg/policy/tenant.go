package policy

import (
	"path"
	"strings"

	"github.com/agentpulse/notification-service/pkg/event"
)

// TenantMatch is one entry of a tenant rule's matchAny. An entry matches an event when the
// event type matches one of EventTypes (if any are given) and every PayloadMatch field is
// present and equal to its value. An empty entry matches every event.
type TenantMatch struct {
	// EventTypes may use * as a wildcard, as workspace rules do.
	EventTypes []string `json:"eventTypes,omitempty"`
	// PayloadMatch maps a dotted payload path to the string, number or boolean it must equal.
	// Equality is exact: text is compared with case, and "3" is not 3.
	PayloadMatch map[string]any `json:"payloadMatch,omitempty"`
}

// TenantRule is a routing rule an app integration registers for its own tenant. It applies
// when any entry of MatchAny matches.
type TenantRule struct {
	ID       string `json:"id"`
	TenantID string `json:"tenantId"`
	Name     string `json:"name"`
	// AttentionClass is the class a matching event gets. When empty the rule only chooses
	// channels and the event is classed as if no rule had matched: standard.
	AttentionClass string        `json:"attentionClass,omitempty"`
	MatchAny       []TenantMatch `json:"matchAny"`
	// Channels narrows where a matching event may be sent. A critical decision ignores it.
	Channels []string `json:"channels,omitempty"`
	// BypassDigest keeps a matching event out of the digest. It never makes one critical.
	BypassDigest bool `json:"bypassDigest,omitempty"`
}

// HasCondition reports whether the entry narrows anything: it requires a payload value, or
// it lists event types none of which is made of wildcards alone. A critical rule needs
// this of every entry, or it would make everything critical.
func (m TenantMatch) HasCondition() bool {
	if len(m.PayloadMatch) > 0 {
		return true
	}
	if len(m.EventTypes) == 0 {
		return false
	}
	// The list is "any of", so one catch-all item makes the whole list catch everything.
	for _, t := range m.EventTypes {
		if strings.Trim(t, "*?") == "" {
			return false
		}
	}
	return true
}

// Matches reports whether the event satisfies this entry.
func (m TenantMatch) Matches(evt event.Event) bool {
	if len(m.EventTypes) > 0 && !anyPattern(m.EventTypes, evt.EventType) {
		return false
	}
	for field, want := range m.PayloadMatch {
		got, ok := lookup(evt.Payload, strings.Split(field, "."))
		if !ok || !sameScalar(got, want) {
			return false
		}
	}
	return true
}

// Matches reports whether any entry of the rule matches the event. A critical rule ignores
// an entry with no condition even if one was somehow stored, so bad data cannot make
// everything critical.
func (r TenantRule) Matches(evt event.Event) bool {
	for _, m := range r.MatchAny {
		if r.AttentionClass == event.AttentionCritical && !m.HasCondition() {
			continue
		}
		if m.Matches(evt) {
			return true
		}
	}
	return false
}

func (r TenantRule) decision() PolicyDecision {
	d := PolicyDecision{
		AttentionClass: r.AttentionClass,
		MatchedRule:    r.Name,
		Reason:         "matched tenant rule " + r.Name,
		BypassDigest:   r.BypassDigest,
	}
	if d.AttentionClass == "" {
		// The class falls through to the default, which Attention Intelligence may refine.
		d.AttentionClass, d.Adaptive = event.AttentionStandard, true
		d.Reason += " for its channels; default standard"
	}
	if d.AttentionClass != event.AttentionCritical && len(r.Channels) > 0 {
		d.Channels = append([]string(nil), r.Channels...)
	}
	return d
}

// EvaluateTenant decides a tenant's event: the workspace's locked critical rules first, so
// no tenant rule can shadow them, then the tenant's own rules in order. The workspace's
// other rules do not apply to tenant events. When nothing matches the second result is
// false and the caller applies the default.
func (e *Engine) EvaluateTenant(tenantRules []TenantRule, evt event.Event) (PolicyDecision, bool) {
	for _, rule := range e.snapshot() {
		if rule.Disabled || !rule.Locked || rule.Then.AttentionClass != event.AttentionCritical {
			continue
		}
		if Matches(rule.When, evt) {
			return PolicyDecision{AttentionClass: event.AttentionCritical, Reason: rule.Then.Reason, MatchedRule: rule.Name}, true
		}
	}
	for _, rule := range tenantRules {
		if rule.Matches(evt) {
			return rule.decision(), true
		}
	}
	return PolicyDecision{}, false
}

func anyPattern(patterns []string, value string) bool {
	for _, p := range patterns {
		// An empty item names no event type; unlike an empty rule field it matches nothing.
		if ok, err := path.Match(p, value); err == nil && ok && p != "" {
			return true
		}
	}
	return false
}

// sameScalar compares a payload value with a rule's value without converting between kinds.
func sameScalar(got, want any) bool {
	switch w := want.(type) {
	case string:
		g, ok := got.(string)
		return ok && g == w
	case bool:
		g, ok := got.(bool)
		return ok && g == w
	}
	// Both numbers: JSON decodes to float64, but events built in Go may carry other kinds.
	g, gok := numeric(got)
	w, wok := numeric(want)
	return gok && wok && g == w
}

func numeric(v any) (float64, bool) {
	if _, isText := v.(string); isText {
		return 0, false
	}
	return number(v)
}
