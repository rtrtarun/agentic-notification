package preferences

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

// Limits on a tenant person's muted event types.
const (
	maxTenantMutes      = 50
	maxTenantMuteLength = 100
	// localZone is the name time.LoadLocation gives the host's zone; a stored preference
	// must never depend on where the service happens to run.
	localZone = "Local"
	// tenantMutedReason is recorded when a mute holds an event back.
	tenantMutedReason = "muted in this person's preferences"
)

// clockPattern is a 24-hour "HH:MM" time with leading zeros, nothing more.
var clockPattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// ErrTenantNotFound means the person has no preferences stored.
var ErrTenantNotFound = errors.New("preferences not found")

// ValidationError names the first field that was refused. The message never repeats the
// value, so it is safe to send back and to log. It wraps ErrInvalid.
type ValidationError struct {
	Field   string
	Message string
}

// Error returns "field: message".
func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

// Unwrap lets errors.Is(err, ErrInvalid) match.
func (e *ValidationError) Unwrap() error { return ErrInvalid }

// TenantQuietHours is a daily window, in Timezone, in which a person's standard events are
// held back. It may cross midnight (22:00 to 07:00). Being set means it is on.
type TenantQuietHours struct {
	// Start and End are 24-hour "HH:MM" clock times; they must differ.
	Start string
	End   string
	// Timezone is an IANA zone name such as "Asia/Kolkata".
	Timezone string
}

// TenantPreferences are what one person of an app integration asked for. They never apply
// to the console workspace, and workspace preferences never apply to them.
type TenantPreferences struct {
	// QuietHours is nil when the person has none.
	QuietHours *TenantQuietHours
	// MutedEventTypes are event types or path.Match patterns such as "task.*", matched
	// case-sensitively. Never nil after NormaliseTenant.
	MutedEventTypes []string
	// UpdatedAt is when the stored row last changed; set by the store.
	UpdatedAt time.Time
}

// Empty reports whether nothing is set.
func (p TenantPreferences) Empty() bool {
	return p.QuietHours == nil && len(p.MutedEventTypes) == 0
}

// NormaliseTenant validates preferences strictly and returns a copy that owns its slices,
// with MutedEventTypes never nil. Nothing is trimmed or case-folded: a value is accepted
// exactly as sent or refused. The first bad field is returned as a *ValidationError.
func NormaliseTenant(p TenantPreferences) (TenantPreferences, error) {
	out := TenantPreferences{MutedEventTypes: []string{}}
	if q := p.QuietHours; q != nil {
		if err := validateTenantQuietHours(*q); err != nil {
			return TenantPreferences{}, err
		}
		copied := *q
		out.QuietHours = &copied
	}
	if len(p.MutedEventTypes) > maxTenantMutes {
		return TenantPreferences{}, &ValidationError{"mutedEventTypes", fmt.Sprintf("must have at most %d entries", maxTenantMutes)}
	}
	seen := make(map[string]bool, len(p.MutedEventTypes))
	for _, m := range p.MutedEventTypes {
		if err := validateTenantMute(m); err != nil {
			return TenantPreferences{}, err
		}
		if seen[m] {
			return TenantPreferences{}, &ValidationError{"mutedEventTypes", "must not repeat an entry"}
		}
		seen[m] = true
		out.MutedEventTypes = append(out.MutedEventTypes, m)
	}
	return out, nil
}

func validateTenantQuietHours(q TenantQuietHours) error {
	if !clockPattern.MatchString(q.Start) {
		return &ValidationError{"quietHours.start", "must be a 24-hour time such as 22:00"}
	}
	if !clockPattern.MatchString(q.End) {
		return &ValidationError{"quietHours.end", "must be a 24-hour time such as 07:00"}
	}
	if q.Start == q.End {
		return &ValidationError{"quietHours.end", "must differ from quietHours.start"}
	}
	if q.Timezone == "" {
		return &ValidationError{"quietHours.timezone", "is required"}
	}
	if q.Timezone == localZone {
		return &ValidationError{"quietHours.timezone", "must be an IANA zone name such as Asia/Kolkata, not Local"}
	}
	if _, err := time.LoadLocation(q.Timezone); err != nil {
		return &ValidationError{"quietHours.timezone", "must be an IANA zone name such as Asia/Kolkata"}
	}
	return nil
}

func validateTenantMute(m string) error {
	if m == "" || !utf8.ValidString(m) || utf8.RuneCountInString(m) > maxTenantMuteLength {
		return &ValidationError{"mutedEventTypes", fmt.Sprintf("entries must be 1 to %d characters", maxTenantMuteLength)}
	}
	if strings.IndexFunc(m, unicode.IsControl) >= 0 {
		return &ValidationError{"mutedEventTypes", "entries must not contain control characters"}
	}
	if err := policy.ValidatePattern(m); err != nil {
		return &ValidationError{"mutedEventTypes", "entries must be valid patterns such as task.*"}
	}
	return nil
}

// Decide applies the person's preferences to an event the rules have already classified,
// and returns false when nothing changes.
//
//   - A critical event is never adjusted, whatever is set.
//   - A muted event type becomes background with status digest.
//   - A standard event inside quiet hours is delayed until the window ends.
//   - A background event is never delayed by quiet hours.
func (p TenantPreferences) Decide(evt event.Event, now time.Time) (Adjustment, bool) {
	if evt.AttentionClass == event.AttentionCritical {
		return Adjustment{}, false
	}
	if p.mutes(evt.EventType) {
		return Adjustment{AttentionClass: event.AttentionBackground, Status: event.DecisionDigest, Reason: tenantMutedReason}, true
	}
	if evt.AttentionClass != event.AttentionStandard || p.QuietHours == nil {
		return Adjustment{}, false
	}
	q := QuietHours{Enabled: true, Start: p.QuietHours.Start, End: p.QuietHours.End, Timezone: p.QuietHours.Timezone}
	inside, until := q.Window(now)
	if !inside {
		return Adjustment{}, false
	}
	return Adjustment{
		AttentionClass: event.AttentionStandard,
		Status:         event.DecisionDelayed,
		Reason:         "quiet hours until " + until.Format(clockLayout) + " " + q.Timezone,
		Until:          until,
	}, true
}

func (p TenantPreferences) mutes(eventType string) bool {
	if eventType == "" {
		return false
	}
	for _, pattern := range p.MutedEventTypes {
		if ok, _ := path.Match(pattern, eventType); ok {
			return true
		}
	}
	return false
}

// TenantStore keeps tenant preferences. Every method takes the tenant explicitly: a missed
// tenant filter must fail a test, not leak a person's choices.
type TenantStore interface {
	// Put replaces the person's whole preferences. Writing identical preferences changes
	// nothing, not even UpdatedAt.
	Put(ctx context.Context, tenantID, userID string, p TenantPreferences) error
	// Get returns ErrTenantNotFound when the person has none.
	Get(ctx context.Context, tenantID, userID string) (TenantPreferences, error)
	// Delete removes them. Deleting missing preferences is not an error.
	Delete(ctx context.Context, tenantID, userID string) error
}

// TenantService validates ids and preferences, stores them, and decides what they change
// about an event.
type TenantService struct {
	store TenantStore
	now   func() time.Time
}

// NewTenantService returns a TenantService backed by store.
func NewTenantService(store TenantStore) *TenantService {
	return &TenantService{store: store, now: func() time.Time { return time.Now().UTC() }}
}

// WithClock replaces the clock DecideFor uses; for tests.
func (s *TenantService) WithClock(now func() time.Time) *TenantService {
	s.now = now
	return s
}

// Replace validates and stores the person's whole preferences and returns what was stored.
// Preferences with nothing set delete the stored row. Repeating the same call changes nothing.
func (s *TenantService) Replace(ctx context.Context, tenantID, userID string, p TenantPreferences) (TenantPreferences, error) {
	if err := checkTenantIDs(tenantID, userID); err != nil {
		return TenantPreferences{}, err
	}
	next, err := NormaliseTenant(p)
	if err != nil {
		return TenantPreferences{}, err
	}
	if next.Empty() {
		if err := s.store.Delete(ctx, tenantID, userID); err != nil {
			return TenantPreferences{}, fmt.Errorf("delete tenant preferences: %w", err)
		}
		return next, nil
	}
	if err := s.store.Put(ctx, tenantID, userID, next); err != nil {
		return TenantPreferences{}, fmt.Errorf("store tenant preferences: %w", err)
	}
	return next, nil
}

// Get returns the person's preferences, or ErrTenantNotFound.
func (s *TenantService) Get(ctx context.Context, tenantID, userID string) (TenantPreferences, error) {
	if err := checkTenantIDs(tenantID, userID); err != nil {
		return TenantPreferences{}, err
	}
	p, err := s.store.Get(ctx, tenantID, userID)
	if errors.Is(err, ErrTenantNotFound) {
		return TenantPreferences{}, ErrTenantNotFound
	}
	if err != nil {
		return TenantPreferences{}, fmt.Errorf("read tenant preferences: %w", err)
	}
	return p, nil
}

// Delete removes the person's preferences.
func (s *TenantService) Delete(ctx context.Context, tenantID, userID string) error {
	if err := checkTenantIDs(tenantID, userID); err != nil {
		return err
	}
	if err := s.store.Delete(ctx, tenantID, userID); err != nil {
		return fmt.Errorf("delete tenant preferences: %w", err)
	}
	return nil
}

// DecideFor loads the person's preferences and applies them to evt at the service clock's
// now. A person with none stored gets no adjustment. A critical event is answered without
// reading the store, so a store failure can never hold one back.
//
// The tenant and person are passed explicitly until events carry them (phase 40a-4b).
func (s *TenantService) DecideFor(ctx context.Context, tenantID, userID string, evt event.Event) (Adjustment, bool, error) {
	if evt.AttentionClass == event.AttentionCritical {
		return Adjustment{}, false, nil
	}
	p, err := s.store.Get(ctx, tenantID, userID)
	if errors.Is(err, ErrTenantNotFound) {
		return Adjustment{}, false, nil
	}
	if err != nil {
		return Adjustment{}, false, fmt.Errorf("read tenant preferences: %w", err)
	}
	adj, ok := p.Decide(evt, s.now())
	return adj, ok, nil
}

func checkTenantIDs(tenantID, userID string) error {
	if err := tenant.ValidateExternal(tenantID); err != nil {
		return err
	}
	return tenant.ValidateUserID(userID)
}
