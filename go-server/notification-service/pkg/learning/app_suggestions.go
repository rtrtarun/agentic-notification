package learning

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

// Statuses an app sees on /v1/learning/suggestions. They map one to one onto the stored
// adjustment statuses.
const (
	// AppPendingApproval is a stored "proposed" adjustment: it changes nothing yet.
	AppPendingApproval = "PENDING_APPROVAL"
	// AppApproved is a stored "active" adjustment: it shifts matching scores.
	AppApproved = "APPROVED"
	// AppRejected is a stored "rejected" adjustment.
	AppRejected = "REJECTED"
	// AppRetired is a stored "retired" adjustment.
	AppRetired = "RETIRED"
)

// Decisions an app's admin can make on a suggestion.
const (
	// DecisionApprove makes a pending suggestion active.
	DecisionApprove = "approve"
	// DecisionReject refuses a pending suggestion.
	DecisionReject = "reject"
	// DecisionRetire switches an approved suggestion off.
	DecisionRetire = "retire"
)

const (
	// MaxRationaleChars bounds the app's rationale.
	MaxRationaleChars = 1000
	// MaxOpenSuggestionsPerTenant caps a tenant's pending and approved suggestions together. A new
	// suggestion beyond it is refused with a 409; an identical repeat of an existing one is not new.
	MaxOpenSuggestionsPerTenant = 100
	// MaxSuggestionsPerTenant caps every suggestion a tenant keeps, rejected and retired ones included.
	// It equals the most a list returns, so a list is never silently cut short.
	MaxSuggestionsPerTenant = maxAdjustmentsListed
	// MaxDecidedByChars bounds the name of whoever decided.
	MaxDecidedByChars = 128
	// ClaimedNote is shown with the app's evidence, so it is never mistaken for a count.
	ClaimedNote = "claimed by the app"
	// approvedSummary is the reason text of an approved app adjustment in an event's reasons. It holds
	// none of the app's own words.
	approvedSummary = "approved by the app's admin"
)

// Errors of the app suggestion flow. The HTTP layer maps them to status codes.
var (
	// ErrInvalidSuggestion wraps every validation problem (400). Its text names the field and never
	// repeats a value.
	ErrInvalidSuggestion = errors.New("invalid suggestion")
	// ErrSuggestionConflict is a submit that cannot be taken in the suggestion's present state (409).
	ErrSuggestionConflict = errors.New("suggestion conflict")
	// ErrWrongState is a decision the suggestion's present state does not allow (409).
	ErrWrongState = errors.New("the suggestion is not in a state that allows this decision")
)

// Same shapes as /v1/notify accepts for a source and an event type (see pkg/appnotify), so a
// suggestion can only name what an event can carry.
var (
	appSourcePattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,49}$`)
	appEventTypePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
)

// TenantRuleReader reads one tenant's rules, to find the critical ones. *rules.TenantService
// satisfies it.
type TenantRuleReader interface {
	List(ctx context.Context, tenantID string) ([]policy.TenantRule, error)
}

// EvidenceCounter counts a tenant's attributed signals. *feedback.TenantSignalCounter and
// *feedback.PostgresStore satisfy it.
type EvidenceCounter interface {
	CountTenantSignals(ctx context.Context, tenantID string, since time.Time) (map[feedback.SignalScope]feedback.SignalCounts, error)
}

// EventPattern is the one kind of event a suggestion is about.
type EventPattern struct {
	Source    string `json:"source"`
	EventType string `json:"eventType"`
}

// CountedEvidence is what AgentPulse counted itself: the tenant's own attributed feedback on
// non-critical events of the pattern, within the window. It holds counts only.
type CountedEvidence struct {
	Positive   int `json:"positive"`
	Negative   int `json:"negative"`
	Snoozed    int `json:"snoozed"`
	Signals    int `json:"signals"`
	People     int `json:"people"`
	WindowDays int `json:"windowDays"`
}

// AppClaimedEvidence is the app's claimed evidence as shown, with its label.
type AppClaimedEvidence struct {
	SignalCount int    `json:"signalCount"`
	Rationale   string `json:"rationale"`
	Note        string `json:"note"`
}

// AppSuggestion is a suggestion as an app sees it.
type AppSuggestion struct {
	ID              string             `json:"id"`
	TenantID        string             `json:"tenantId"`
	EventPattern    EventPattern       `json:"eventPattern"`
	Delta           int                `json:"delta"`
	Status          string             `json:"status"`
	ClaimedEvidence AppClaimedEvidence `json:"claimedEvidence"`
	CountedEvidence CountedEvidence    `json:"countedEvidence"`
	CreatedAt       time.Time          `json:"createdAt"`
	UpdatedAt       time.Time          `json:"updatedAt"`
	DecidedBy       string             `json:"decidedBy,omitempty"`
	DecidedAt       *time.Time         `json:"decidedAt,omitempty"`
}

// SubmitInput is one POST /v1/learning/suggestions request.
type SubmitInput struct {
	TenantID    string
	Source      string // empty means the configured default source
	EventType   string
	Delta       int
	SignalCount int
	Rationale   string
}

// AppSuggestionConfig tunes AppSuggestions. Zero values use the defaults.
type AppSuggestionConfig struct {
	// DefaultSource is the source of a suggestion that names none.
	DefaultSource string
	// MaxDelta bounds the shift either way. A value of zero or less uses DefaultMaxAdjustment.
	MaxDelta int
	// Lookback is how far back counted evidence reads. Zero uses DefaultLookback.
	Lookback time.Duration
}

// AppSuggestions lets an app propose a bounded score shift for one kind of its own events. A
// suggestion changes nothing until the app's admin approves it. Once approved it shifts the
// heuristic score of that tenant's matching non-critical events and nothing else: critical
// events never reach the heuristic, and a scope covered by a locked or critical rule is
// refused (checked at submit, at approve and at every snapshot refresh).
type AppSuggestions struct {
	repo        TenantAdjustmentRepository
	rules       RuleReader
	tenantRules TenantRuleReader
	counter     EvidenceCounter
	refresh     func(context.Context) error
	cfg         AppSuggestionConfig
	logger      *slog.Logger
	now         func() time.Time
	mu          sync.Mutex // one change at a time in this process
}

// NewAppSuggestions wires the service. refresh reloads the heuristic's snapshot after a
// decision (Tuner.RefreshSnapshot); nil means none is kept.
func NewAppSuggestions(repo TenantAdjustmentRepository, rules RuleReader, tenantRules TenantRuleReader, counter EvidenceCounter, refresh func(context.Context) error, cfg AppSuggestionConfig) *AppSuggestions {
	if cfg.MaxDelta <= 0 {
		cfg.MaxDelta = DefaultMaxAdjustment
	}
	if cfg.Lookback <= 0 {
		cfg.Lookback = DefaultLookback
	}
	return &AppSuggestions{repo: repo, rules: rules, tenantRules: tenantRules, counter: counter, refresh: refresh, cfg: cfg, logger: slog.Default(), now: time.Now}
}

// WithClock replaces the clock; tests use it.
func (s *AppSuggestions) WithClock(now func() time.Time) *AppSuggestions {
	s.now = now
	return s
}

// WithLogger sets the logger. Nothing about a tenant, a person or the app's text is logged.
func (s *AppSuggestions) WithLogger(l *slog.Logger) *AppSuggestions {
	if l != nil {
		s.logger = l
	}
	return s
}

// Submit records a suggestion as pending approval.
//
//   - No suggestion for the pattern yet: a new pending one.
//   - A pending one with the same delta and claimed evidence: that one, unchanged (a safe retry).
//   - A pending one that differs: ErrSuggestionConflict.
//   - An approved one: ErrSuggestionConflict; retire it first.
//   - A rejected or retired one: pending again with the new values.
//
// ErrTuneGuardrail when a locked or critical rule covers the pattern.
func (s *AppSuggestions) Submit(ctx context.Context, in SubmitInput) (AppSuggestion, error) {
	in, err := s.validate(in)
	if err != nil {
		return AppSuggestion{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.guardrail(ctx, in.TenantID, in.Source, in.EventType); err != nil {
		return AppSuggestion{}, err
	}
	id := TenantAdjustmentID(in.TenantID, in.Source, in.EventType)
	claimed := ClaimedEvidence{SignalCount: in.SignalCount, Rationale: in.Rationale}
	now := s.now().UTC()
	prior, err := s.repo.GetTenant(ctx, in.TenantID, id)
	var adj Adjustment
	var prev string // empty for a new pattern: insert only if absent
	switch {
	case errors.Is(err, ErrAdjustmentNotFound):
		if err := s.checkCap(ctx, in.TenantID, true); err != nil {
			return AppSuggestion{}, err
		}
		adj = Adjustment{
			ID: id, TenantID: in.TenantID, Origin: OriginApp, Source: in.Source, EventType: in.EventType,
			Delta: in.Delta, Status: AdjustmentProposed, ClaimedEvidence: claimed, CreatedAt: now, UpdatedAt: now,
		}
	case err != nil:
		return AppSuggestion{}, fmt.Errorf("read suggestion: %w", err)
	case prior.Status == AdjustmentProposed:
		if prior.Delta == in.Delta && prior.ClaimedEvidence == claimed {
			return s.view(ctx, prior), nil
		}
		return AppSuggestion{}, fmt.Errorf("%w: a different suggestion for this event pattern is waiting for a decision", ErrSuggestionConflict)
	case prior.Status == AdjustmentActive:
		return AppSuggestion{}, fmt.Errorf("%w: a suggestion for this event pattern is approved; retire it first", ErrSuggestionConflict)
	default: // rejected or retired: proposed again with the new values
		if err := s.checkCap(ctx, in.TenantID, false); err != nil {
			return AppSuggestion{}, err
		}
		prev = prior.Status
		adj = prior
		adj.Delta, adj.Status, adj.ClaimedEvidence, adj.UpdatedAt = in.Delta, AdjustmentProposed, claimed, now
		adj.ResolvedBy, adj.ResolvedAt = "", nil
	}
	if err := s.repo.SaveTenantIf(ctx, adj, prev); err != nil {
		if errors.Is(err, ErrWrongState) {
			return AppSuggestion{}, fmt.Errorf("%w: the suggestion for this event pattern changed while it was saved; retry", ErrSuggestionConflict)
		}
		return AppSuggestion{}, fmt.Errorf("save suggestion: %w", err)
	}
	return s.view(ctx, adj), nil
}

// checkCap refuses a suggestion that would take the tenant over a limit: the open cap always, the
// total cap too when the suggestion is for a new pattern. The count is per process-visible state: a
// concurrent submit on another replica can overshoot it by a few, which is harmless.
func (s *AppSuggestions) checkCap(ctx context.Context, tenantID string, newPattern bool) error {
	all, err := s.repo.ListTenant(ctx, tenantID, "")
	if err != nil {
		return fmt.Errorf("count suggestions: %w", err)
	}
	open := 0
	for _, a := range all {
		if a.Status == AdjustmentProposed || a.Status == AdjustmentActive {
			open++
		}
	}
	if open >= MaxOpenSuggestionsPerTenant {
		return fmt.Errorf("%w: at most %d pending or approved suggestions per tenant; reject or retire some first", ErrSuggestionConflict, MaxOpenSuggestionsPerTenant)
	}
	if newPattern && len(all) >= MaxSuggestionsPerTenant {
		return fmt.Errorf("%w: at most %d suggestions per tenant, rejected and retired included", ErrSuggestionConflict, MaxSuggestionsPerTenant)
	}
	return nil
}

// List returns the tenant's suggestions with the status (any when empty), newest first, with the
// counted evidence read once for all of them.
func (s *AppSuggestions) List(ctx context.Context, tenantID, status string) ([]AppSuggestion, error) {
	if err := tenant.ValidateExternal(tenantID); err != nil {
		return nil, err
	}
	stored := ""
	if status != "" {
		var ok bool
		if stored, ok = storedStatus(status); !ok {
			return nil, fmt.Errorf("%w: status must be %s, %s, %s or %s", ErrInvalidSuggestion, AppPendingApproval, AppApproved, AppRejected, AppRetired)
		}
	}
	list, err := s.repo.ListTenant(ctx, tenantID, stored)
	if err != nil {
		return nil, fmt.Errorf("list suggestions: %w", err)
	}
	counts, err := s.counter.CountTenantSignals(ctx, tenantID, s.since())
	if err != nil {
		return nil, fmt.Errorf("count evidence: %w", err)
	}
	out := make([]AppSuggestion, 0, len(list))
	for _, a := range list {
		out = append(out, s.present(a, counts))
	}
	return out, nil
}

// Decide approves, rejects or retires a suggestion. decidedBy names the admin who decided.
// ErrAdjustmentNotFound for an unknown id or another tenant's, ErrWrongState when the decision does
// not fit the suggestion's status, ErrTuneGuardrail at approve when a protected rule now covers the
// pattern.
func (s *AppSuggestions) Decide(ctx context.Context, tenantID, id, decision, decidedBy string) (AppSuggestion, error) {
	if err := tenant.ValidateExternal(tenantID); err != nil {
		return AppSuggestion{}, err
	}
	switch decision {
	case DecisionApprove, DecisionReject, DecisionRetire:
	default:
		return AppSuggestion{}, fmt.Errorf("%w: decision must be %s, %s or %s", ErrInvalidSuggestion, DecisionApprove, DecisionReject, DecisionRetire)
	}
	if n := utf8.RuneCountInString(decidedBy); n < 1 || n > MaxDecidedByChars || strings.IndexFunc(decidedBy, unicode.IsControl) >= 0 {
		return AppSuggestion{}, fmt.Errorf("%w: decidedBy must be 1 to %d printable characters", ErrInvalidSuggestion, MaxDecidedByChars)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	adj, err := s.repo.GetTenant(ctx, tenantID, id)
	if err != nil {
		return AppSuggestion{}, err
	}
	next, wanted := AdjustmentActive, AdjustmentProposed
	switch decision {
	case DecisionReject:
		next = AdjustmentRejected
	case DecisionRetire:
		next, wanted = AdjustmentRetired, AdjustmentActive
	}
	if adj.Status != wanted {
		return AppSuggestion{}, ErrWrongState
	}
	version := adj.Version
	if decision != DecisionReject {
		if decision == DecisionApprove {
			if err := s.guardrail(ctx, tenantID, adj.Source, adj.EventType); err != nil {
				return AppSuggestion{}, err
			}
			if adj.Delta == 0 || adj.Delta > s.cfg.MaxDelta || adj.Delta < -s.cfg.MaxDelta {
				return AppSuggestion{}, ErrTuneGuardrail
			}
		}
		max, err := s.repo.MaxVersionTenant(ctx, tenantID)
		if err != nil {
			return AppSuggestion{}, fmt.Errorf("read version: %w", err)
		}
		version = max + 1
	}
	now := s.now().UTC()
	adj.Status, adj.ResolvedBy, adj.ResolvedAt, adj.UpdatedAt, adj.Version = next, decidedBy, &now, now, version
	if err := s.repo.SaveTenantIf(ctx, adj, wanted); err != nil {
		if errors.Is(err, ErrWrongState) {
			return AppSuggestion{}, err
		}
		return AppSuggestion{}, fmt.Errorf("save suggestion: %w", err)
	}
	if decision != DecisionReject && s.refresh != nil {
		// The decision stands whatever happens here; the snapshot catches up on its next refresh.
		if err := s.refresh(ctx); err != nil {
			s.logger.Warn("refreshing the learned adjustments after an app decision failed; the next refresh will catch up", "error", err)
		}
	}
	return s.view(ctx, adj), nil
}

func (s *AppSuggestions) validate(in SubmitInput) (SubmitInput, error) {
	if err := tenant.ValidateExternal(in.TenantID); err != nil {
		return in, err
	}
	if in.Source == "" {
		in.Source = s.cfg.DefaultSource
	}
	switch {
	case !appSourcePattern.MatchString(in.Source):
		return in, fmt.Errorf("%w: eventPattern.source must be 1 to 50 characters of lowercase letters, digits, '.', '_' or '-', starting with a letter or digit", ErrInvalidSuggestion)
	case !appEventTypePattern.MatchString(in.EventType):
		return in, fmt.Errorf("%w: eventPattern.eventType is required: 1 to 100 characters of letters, digits, '.', '_' or '-', starting with a letter or digit", ErrInvalidSuggestion)
	case in.Delta == 0 || in.Delta > s.cfg.MaxDelta || in.Delta < -s.cfg.MaxDelta:
		return in, fmt.Errorf("%w: delta must be a whole number other than 0, at most %d either way", ErrInvalidSuggestion, s.cfg.MaxDelta)
	case in.SignalCount < 0:
		return in, fmt.Errorf("%w: signalCount must not be negative", ErrInvalidSuggestion)
	case utf8.RuneCountInString(in.Rationale) > MaxRationaleChars:
		return in, fmt.Errorf("%w: rationale must be at most %d characters", ErrInvalidSuggestion, MaxRationaleChars)
	case !plainText(in.Rationale):
		return in, fmt.Errorf("%w: rationale must be valid text without control characters other than line breaks and tabs", ErrInvalidSuggestion)
	}
	return in, nil
}

// plainText accepts valid UTF-8 without control characters, except line breaks and tabs. A NUL
// would also be refused by the database.
func plainText(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
			return false
		}
	}
	return true
}

// guardrail refuses a pattern that a critical or locked rule covers: a workspace rule that is
// locked or critical (as the console's tuning does), or a tenant critical rule with an entry that
// matches every event of the type. A critical entry that needs a payload value does not block:
// critical events never reach the heuristic, so the shift can only touch the same type's
// non-critical events.
func (s *AppSuggestions) guardrail(ctx context.Context, tenantID, source, eventType string) error {
	workspace, err := s.rules.List(ctx)
	if err != nil {
		return fmt.Errorf("read rules: %w", err)
	}
	if coveredByProtectedRule(workspace, source, eventType) {
		return ErrTuneGuardrail
	}
	own, err := s.tenantRules.List(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("read tenant rules: %w", err)
	}
	if tenantCriticalCovers(own, eventType) {
		return ErrTuneGuardrail
	}
	return nil
}

// tenantCriticalCovers reports whether a tenant critical rule has an entry that matches every
// event of the type: its event types match and it asks for no payload value.
func tenantCriticalCovers(rules []policy.TenantRule, eventType string) bool {
	probe := event.Event{EventType: eventType}
	for _, r := range rules {
		if r.AttentionClass != event.AttentionCritical {
			continue
		}
		for _, m := range r.MatchAny {
			if len(m.PayloadMatch) == 0 && m.HasCondition() && m.Matches(probe) {
				return true
			}
		}
	}
	return false
}

func (s *AppSuggestions) since() time.Time { return s.now().Add(-s.cfg.Lookback) }

// view presents one suggestion with its counted evidence. A counting failure shows zeroes and is
// logged: the decision or submission it belongs to already happened.
func (s *AppSuggestions) view(ctx context.Context, a Adjustment) AppSuggestion {
	counts, err := s.counter.CountTenantSignals(ctx, a.TenantID, s.since())
	if err != nil {
		s.logger.Warn("counting evidence for an app suggestion failed; showing none", "error", err)
		counts = nil
	}
	return s.present(a, counts)
}

func (s *AppSuggestions) present(a Adjustment, counts map[feedback.SignalScope]feedback.SignalCounts) AppSuggestion {
	n := counts[feedback.NewSignalScope(a.Source, a.EventType)]
	return AppSuggestion{
		ID: a.ID, TenantID: a.TenantID, EventPattern: EventPattern{Source: a.Source, EventType: a.EventType},
		Delta: a.Delta, Status: appStatus(a.Status),
		ClaimedEvidence: AppClaimedEvidence{SignalCount: a.ClaimedEvidence.SignalCount, Rationale: a.ClaimedEvidence.Rationale, Note: ClaimedNote},
		CountedEvidence: CountedEvidence{
			Positive: n.Positive, Negative: n.Negative, Snoozed: n.Snoozed, Signals: n.Signals, People: n.People,
			WindowDays: int(s.cfg.Lookback / (24 * time.Hour)),
		},
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, DecidedBy: a.ResolvedBy, DecidedAt: a.ResolvedAt,
	}
}

func appStatus(stored string) string {
	switch stored {
	case AdjustmentProposed:
		return AppPendingApproval
	case AdjustmentActive:
		return AppApproved
	case AdjustmentRejected:
		return AppRejected
	default:
		return AppRetired
	}
}

func storedStatus(app string) (string, bool) {
	switch app {
	case AppPendingApproval:
		return AdjustmentProposed, true
	case AppApproved:
		return AdjustmentActive, true
	case AppRejected:
		return AdjustmentRejected, true
	case AppRetired:
		return AdjustmentRetired, true
	}
	return "", false
}
