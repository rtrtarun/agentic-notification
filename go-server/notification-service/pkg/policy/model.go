package policy

// RuleCondition says which events a rule applies to. An empty field matches
// anything. Each field may use * as a wildcard, for example "acme/*".
type RuleCondition struct {
	Source     string `json:"source,omitempty" yaml:"source,omitempty"`
	EventType  string `json:"eventType,omitempty" yaml:"eventType,omitempty"`
	Repository string `json:"repository,omitempty" yaml:"repository,omitempty"`
	// PayloadMatch narrows the rule to events whose contents satisfy every predicate.
	PayloadMatch []Predicate `json:"payloadMatch,omitempty" yaml:"payloadMatch,omitempty"`
}

type RuleOutcome struct {
	AttentionClass string `json:"attentionClass" yaml:"attentionClass"`
	Reason         string `json:"reason" yaml:"reason"`
	// Adaptive lets Attention Intelligence refine the outcome of this rule: a
	// standard event may be moved to background. It never applies to a critical
	// rule, and an explicit rule without it is never second-guessed.
	Adaptive bool `json:"adaptive,omitempty" yaml:"adaptive,omitempty"`
	// Channels sends events this rule matches to these channels instead of the ones the
	// class is routed to. Never allowed on a critical rule.
	Channels []string `json:"channels,omitempty" yaml:"channels,omitempty"`
}

// Rule maps a condition to an attention class. Rules run top to bottom and the
// first match wins.
type Rule struct {
	// ID is assigned by the service; rules from a file get one when they are first stored.
	ID          string        `json:"id,omitempty" yaml:"id,omitempty"`
	Name        string        `json:"name" yaml:"name"`
	Description string        `json:"description,omitempty" yaml:"description,omitempty"`
	When        RuleCondition `json:"when" yaml:"when"`
	Then        RuleOutcome   `json:"then" yaml:"then"`
	// Disabled rules are kept but never match.
	Disabled bool `json:"disabled,omitempty" yaml:"disabled,omitempty"`
	// Locked rules protect critical routing: they cannot be edited, disabled or
	// removed through the API, and always run before unlocked rules.
	Locked bool `json:"locked,omitempty" yaml:"locked,omitempty"`
}

type PolicyDecision struct {
	AttentionClass string
	Reason         string
	MatchedRule    string
	// Adaptive is true when the rule allows Attention Intelligence to refine its outcome.
	Adaptive bool
	// Channels is the matched rule's channel override; empty means route by class.
	Channels []string
	// BypassDigest is set by a tenant rule that keeps its events out of the digest.
	// It never changes whether an event is critical.
	BypassDigest bool
}
