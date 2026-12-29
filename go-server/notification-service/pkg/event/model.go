package event

import (
	"errors"
	"time"
)

type DecisionState struct {
	Status       string  `json:"status"`
	Reason       string  `json:"reason"`
	ModelVersion string  `json:"modelVersion,omitempty"`
	Confidence   float64 `json:"confidence,omitempty"`
	MatchedRule  string  `json:"matchedRule,omitempty"`
}

type Event struct {
	ID             string         `json:"id"`
	Source         string         `json:"source"`
	EventType      string         `json:"eventType"`
	Repository     string         `json:"repository,omitempty"`
	AttentionClass string         `json:"attentionClass"`
	DecisionState  *DecisionState `json:"decisionState,omitempty"`
	DedupKey       string         `json:"dedupKey,omitempty"`
	ThreadID       string         `json:"threadId,omitempty"`
	MergedInto     string         `json:"mergedInto,omitempty"`
	// TraceID groups the steps of one agent run; ParentEventID is the step that led to this one;
	// AgentName says which agent produced it. All three are optional and empty for webhooks.
	TraceID       string                 `json:"traceId,omitempty"`
	ParentEventID string                 `json:"parentEventId,omitempty"`
	AgentName     string                 `json:"agentName,omitempty"`
	Payload       map[string]interface{} `json:"payload"`
	// CreatedAt is when the event was stored. Set by the repository.
	CreatedAt time.Time `json:"createdAt,omitempty"`
	// AttentionPending is set by the pipeline when it saves a non-critical event that the
	// asynchronous attention worker must still decide on. It is not part of the API.
	AttentionPending bool `json:"-"`
	// RouteChannels is the channel override of the rule that matched, set while the pipeline
	// decides. It is not stored: the worker reads it again from the current rule.
	RouteChannels []string `json:"-"`
	// TenantID is the app workspace the event belongs to. Empty means the default workspace.
	// The remaining fields are only set on tenant events (POST /v1/notify) and are never part of
	// the console API.
	TenantID string `json:"-"`
	// RecipientID is the one person in TenantID the event is for.
	RecipientID string `json:"-"`
	// IdempotencyKey is the app's own key for the event, unique per tenant.
	IdempotencyKey string `json:"-"`
	// Title and Body are the human text of a tenant event; workspace events carry theirs in Payload.
	Title string `json:"-"`
	Body  string `json:"-"`
	// InApp marks an event that is shown in the recipient's in-app feed.
	InApp bool `json:"-"`
	// RequestedChannels are the channels the app asked for on a tenant event (empty means all). They
	// only narrow where a non-critical event goes and are not stored.
	RequestedChannels []string `json:"-"`
}

// DefaultTenant is the tenant id of the workspace's own events. An empty Event.TenantID means it.
const DefaultTenant = "default"

// IsDefaultTenant reports whether the event belongs to the default (console) workspace.
func (e Event) IsDefaultTenant() bool {
	return e.TenantID == "" || e.TenantID == DefaultTenant
}

const (
	AttentionCritical   = "critical"
	AttentionStandard   = "standard"
	AttentionBackground = "background"
)

const (
	DecisionSent           = "sent"
	DecisionQueued         = "queued"
	DecisionMerged         = "merged"
	DecisionDigest         = "digest"
	DecisionDelayed        = "delayed"
	DecisionBudgetExceeded = "budget_exceeded"
	// DecisionSending marks an event whose inline delivery is in progress (see the Reserve method).
	DecisionSending = "sending"
)

// hostedTenantChars is the length of a hosted tenant id after its "~".
const hostedTenantChars = 26

// IsHostedTenant reports whether id has the form of the console tenant of a hosted workspace:
// "~" and 26 lowercase base32 characters (pkg/orgs makes them). Such an id is never a valid
// external tenant id and is never DefaultTenant.
func IsHostedTenant(id string) bool {
	if len(id) != 1+hostedTenantChars || id[0] != '~' {
		return false
	}
	for _, c := range id[1:] {
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

// ErrNotAWorkspace is the error of ForTenant for an id that is not DefaultTenant and not a hosted tenant.
var ErrNotAWorkspace = errors.New("not a workspace tenant")

func checkWorkspaceTenant(id string) error {
	if id == DefaultTenant || IsHostedTenant(id) {
		return nil
	}
	return ErrNotAWorkspace
}
