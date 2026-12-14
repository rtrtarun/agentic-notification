package insights

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Limits of the tenant feedback report.
const (
	// DefaultFeedbackWindow is how far back the report looks when the caller gives no since.
	DefaultFeedbackWindow = 30 * 24 * time.Hour
	// MaxFeedbackWindow is the furthest back since may be. It bounds the cost of one query.
	MaxFeedbackWindow = 366 * 24 * time.Hour
	// MaxFeedbackGroups is the most rows one report returns; beyond it Truncated is set.
	MaxFeedbackGroups = 1000
)

// ErrInvalidFeedbackQuery is wrapped by every validation error of TenantFeedback.Report. The text
// names the field and never repeats the value.
var ErrInvalidFeedbackQuery = errors.New("invalid analytics query")

// FeedbackGroup is one row of the report: the notifications of one event type and one label.
//
// A notification counts in the row of each string in payload.labels (so twice with two labels),
// or once under a nil Label when it has none, an empty list, a malformed value or no string items.
// Delivered counts notifications whose decision is sent or queued. Acted, Dismissed, Muted and
// Snoozed count notifications that have at least one such attributed signal, so a repeat counts
// once. Users is the number of distinct recipients.
type FeedbackGroup struct {
	EventType string  `json:"eventType"`
	Label     *string `json:"label"`
	Delivered int64   `json:"delivered"`
	Acted     int64   `json:"acted"`
	Dismissed int64   `json:"dismissed"`
	Muted     int64   `json:"muted"`
	Snoozed   int64   `json:"snoozed"`
	Users     int64   `json:"users"`
}

// TenantFeedbackReport is the answer of GET /v1/analytics/feedback.
type TenantFeedbackReport struct {
	TenantID  string          `json:"tenantId"`
	Since     time.Time       `json:"since"`
	Groups    []FeedbackGroup `json:"groups"`
	Truncated bool            `json:"truncated"`
}

// TenantFeedbackStore counts one tenant's notifications and the signals about them. The tenant is
// always an explicit argument, so no call can count another tenant's or the console's rows.
type TenantFeedbackStore interface {
	// FeedbackGroups returns at most limit rows for the tenant's notifications stored at or after
	// since, sorted by event type and then label (nil first, bytewise). Unattributed feedback is
	// not counted. An empty result is a nil or empty slice, not an error.
	FeedbackGroups(ctx context.Context, tenantID string, since time.Time, limit int) ([]FeedbackGroup, error)
}

// TenantFeedback builds the feedback report of one app integration. It only reads: it calls no
// pipeline, changes no event and decision, and uses no AI, so a critical notification is counted
// like any other and stays critical.
type TenantFeedback struct {
	store TenantFeedbackStore
	now   func() time.Time
}

// NewTenantFeedback builds the service.
func NewTenantFeedback(store TenantFeedbackStore) *TenantFeedback {
	return &TenantFeedback{store: store, now: time.Now}
}

// WithClock replaces the clock; for tests.
func (s *TenantFeedback) WithClock(now func() time.Time) *TenantFeedback {
	s.now = now
	return s
}

// Report returns the tenant's report since the given time; a zero since means the last 30 days.
// The caller has already checked tenantID with tenant.ValidateExternal. since must not be in the
// future and at most 366 days back; otherwise the error wraps ErrInvalidFeedbackQuery.
func (s *TenantFeedback) Report(ctx context.Context, tenantID string, since time.Time) (TenantFeedbackReport, error) {
	now := s.now().UTC()
	if since.IsZero() {
		since = now.Add(-DefaultFeedbackWindow)
	}
	since = since.UTC()
	if since.After(now) {
		return TenantFeedbackReport{}, fmt.Errorf("%w: since must not be in the future", ErrInvalidFeedbackQuery)
	}
	if now.Sub(since) > MaxFeedbackWindow {
		return TenantFeedbackReport{}, fmt.Errorf("%w: since must be at most 366 days ago", ErrInvalidFeedbackQuery)
	}
	groups, err := s.store.FeedbackGroups(ctx, tenantID, since, MaxFeedbackGroups+1)
	if err != nil {
		return TenantFeedbackReport{}, fmt.Errorf("count tenant feedback: %w", err)
	}
	report := TenantFeedbackReport{TenantID: tenantID, Since: since, Groups: groups}
	if len(groups) > MaxFeedbackGroups {
		report.Groups, report.Truncated = groups[:MaxFeedbackGroups], true
	}
	if report.Groups == nil {
		report.Groups = []FeedbackGroup{}
	}
	return report, nil
}
