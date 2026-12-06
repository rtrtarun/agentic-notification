package learning

import (
	"context"
	"errors"
	"time"
)

// Statuses of a score adjustment.
const (
	// AdjustmentProposed is waiting for an admin. It changes nothing.
	AdjustmentProposed = "proposed"
	// AdjustmentActive was approved by an admin and is in force.
	AdjustmentActive = "active"
	// AdjustmentRejected was refused by an admin and is not proposed again.
	AdjustmentRejected = "rejected"
	// AdjustmentRetired was active and was switched off by an admin.
	AdjustmentRetired = "retired"
)

// Statuses of a learning run.
const (
	RunRunning = "running"
	RunDone    = "done"
	RunFailed  = "failed"
)

// Defaults for TunerConfig, fixed by the owner for milestone 38.
const (
	DefaultMinPeople     = 2
	DefaultMaxAdjustment = 20
	DefaultHalfLife      = 14 * 24 * time.Hour
	// PerPersonCap bounds how much one person's (decayed) signals can count for or against a scope.
	PerPersonCap = 3.0
	// smoothing keeps small evidence small: offset = max × (P−N) / (P+N+smoothing).
	smoothing = 2.0
	// StaleRunAfter is how long a run may stay "running" before it is treated as abandoned.
	StaleRunAfter = 10 * time.Minute
)

// Errors the HTTP layer maps to status codes.
var (
	ErrAdjustmentNotFound = errors.New("adjustment not found")
	ErrNotProposed        = errors.New("adjustment is no longer proposed")
	ErrNotActive          = errors.New("adjustment is not active")
	// ErrTuneGuardrail is returned when an adjustment would touch critical or locked routing.
	ErrTuneGuardrail = errors.New("critical and locked rules can never be adjusted by learning")
	ErrRunInProgress = errors.New("a learning run is already in progress")
)

// TuneEvidence says what people did, in counts, with a plain-language summary.
type TuneEvidence struct {
	Positive   int    `json:"positive"`
	Negative   int    `json:"negative"`
	People     int    `json:"people"`
	Signals    int    `json:"signals"`
	WindowDays int    `json:"windowDays"`
	Summary    string `json:"summary"`
}

// Impact is the shadow estimate: recent events replayed through the heuristic
// with and without the adjustment. Nothing is changed by computing it.
type Impact struct {
	Replayed    int `json:"replayed"`
	WouldChange int `json:"wouldChange"`
}

// Adjustment is one proposed or approved score offset for a kind of event.
type Adjustment struct {
	ID         string       `json:"id"`
	Source     string       `json:"source"`
	EventType  string       `json:"eventType"`
	Repository string       `json:"repository,omitempty"`
	Delta      int          `json:"delta"`
	Status     string       `json:"status"`
	Evidence   TuneEvidence `json:"evidence"`
	Impact     Impact       `json:"impact"`
	// Version is the version of the active set when this adjustment last changed it (approved or retired); 0 until then.
	Version    int        `json:"version"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
	ResolvedBy string     `json:"resolvedBy,omitempty"`
	ResolvedAt *time.Time `json:"resolvedAt,omitempty"`

	// The fields below belong to adjustments an app submitted (see AppSuggestions). They are
	// never part of the console's JSON: the console's stores neither read nor return those rows.

	// TenantID is the app workspace of the adjustment. Empty for the console's own.
	TenantID string `json:"-"`
	// Origin is OriginLearned (empty is the same) or OriginApp.
	Origin string `json:"-"`
	// ClaimedEvidence is what the app said backs its suggestion. AgentPulse never uses it.
	ClaimedEvidence ClaimedEvidence `json:"-"`
}

// Origins of an adjustment.
const (
	// OriginLearned is a proposal made by the offline tuner from counted feedback.
	OriginLearned = "learned"
	// OriginApp is a suggestion an app submitted through /v1/learning/suggestions.
	OriginApp = "app"
)

// ClaimedEvidence is the app's own account of why it suggests an adjustment. It is shown next
// to the counted evidence and is never an input to anything AgentPulse decides.
type ClaimedEvidence struct {
	SignalCount int    `json:"signalCount"`
	Rationale   string `json:"rationale"`
}

// Run is one background learning pass.
type Run struct {
	ID            string     `json:"id"`
	Status        string     `json:"status"`
	StartedAt     time.Time  `json:"startedAt"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
	FeedbackRead  int        `json:"feedbackRead"`
	EventsRead    int        `json:"eventsRead"`
	ProposalsMade int        `json:"proposalsMade"`
	Error         string     `json:"error,omitempty"`
}

// AdjustmentRepository keeps adjustments. There is one per scope (source, event type, repository).
// Implementations: MemoryAdjustments and PostgresAdjustments.
type AdjustmentRepository interface {
	// Save inserts an adjustment or replaces the one with the same ID.
	Save(ctx context.Context, a Adjustment) error
	// Get returns ErrAdjustmentNotFound when there is none.
	Get(ctx context.Context, id string) (Adjustment, error)
	// List returns adjustments with the status (all when empty), newest update first.
	List(ctx context.Context, status string) ([]Adjustment, error)
	// MaxVersion is the highest version of any adjustment, 0 when there are none.
	MaxVersion(ctx context.Context) (int, error)
}

// TenantAdjustmentRepository keeps the adjustments apps submitted. The tenant is always an
// explicit argument, so no call can reach another tenant's row by leaving it out, and the
// console's AdjustmentRepository never sees these rows. Implementations: MemoryAdjustments and
// PostgresAdjustments.
type TenantAdjustmentRepository interface {
	// SaveTenant inserts or replaces the app adjustment with a.ID. a.TenantID must be set.
	SaveTenant(ctx context.Context, a Adjustment) error
	// SaveTenantIf is a compare-and-set: it writes a only when the stored row still has status prev, or,
	// when prev is empty, only when no row with a.ID exists. Otherwise it writes nothing and returns
	// ErrWrongState, so two writers that both read the same state cannot both win.
	SaveTenantIf(ctx context.Context, a Adjustment, prev string) error
	// GetTenant returns ErrAdjustmentNotFound when the tenant has no such adjustment, whether the
	// id is unknown or belongs to another tenant or to the console.
	GetTenant(ctx context.Context, tenantID, id string) (Adjustment, error)
	// ListTenant returns the tenant's adjustments with the status (all when empty), newest update
	// first, at most MaxSuggestionsPerTenant (the service never lets a tenant hold more).
	ListTenant(ctx context.Context, tenantID, status string) ([]Adjustment, error)
	// MaxVersionTenant is the highest version among the tenant's adjustments, 0 when there are none.
	MaxVersionTenant(ctx context.Context, tenantID string) (int, error)
	// ListActiveApp returns every tenant's active app adjustment. It is a deliberate cross-tenant
	// read, used only to build the in-memory snapshot the heuristic reads.
	ListActiveApp(ctx context.Context) ([]Adjustment, error)
}

// RunRepository keeps the log of learning runs and makes sure only one is running.
type RunRepository interface {
	// Start records a new running run. A run still marked running that started before staleBefore
	// is first marked failed as abandoned. ErrRunInProgress when another run is running.
	Start(ctx context.Context, r Run, staleBefore time.Time) error
	// Finish records the outcome of a run.
	Finish(ctx context.Context, r Run) error
	// List returns the latest runs, newest first.
	List(ctx context.Context, limit int) ([]Run, error)
}
