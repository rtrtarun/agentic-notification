package feedback

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

// Signals an app integration can report about one person and one notification. They are
// stored in the feedback.action column, only on tenant rows.
const (
	SignalOpened    = "opened"
	SignalActed     = "acted"
	SignalDismissed = "dismissed"
	SignalSnoozed   = "snoozed"
	SignalMuted     = "muted"
)

// MaxTaskIDLength bounds the app's task id, in characters.
const MaxTaskIDLength = 128

const (
	idempotentIDPrefix = "f-"
	idempotentIDHexLen = 32
)

// ErrNotificationNotFound is returned when the notification is unknown, belongs to another
// tenant or belongs to another person. The three cases are not told apart.
var ErrNotificationNotFound = errors.New("notification not found")

var snoozeDurationPattern = regexp.MustCompile(`^[1-9][0-9]{0,3}[mhd]$`)

// TenantStore keeps feedback per tenant. The tenant is always an explicit argument, so no
// call can read or write another tenant's rows by leaving it out.
type TenantStore interface {
	// AddTenant stores f for the tenant. It reports false, and changes nothing, when a row
	// with the same id exists (an idempotent repeat).
	AddTenant(ctx context.Context, tenantID string, f EventFeedback) (bool, error)
	// ListTenant returns the tenant's matching feedback, newest first (ties by higher id first).
	ListTenant(ctx context.Context, tenantID string, f Filter) ([]EventFeedback, error)
}

// TenantEvents finds the notification a signal is about. Both lookups are scoped to the
// tenant and the recipient; ok is false when there is no such event.
type TenantEvents interface {
	GetForRecipient(ctx context.Context, tenantID, userID, eventID string) (evt event.Event, ok bool, err error)
	LatestForTask(ctx context.Context, tenantID, userID, taskID string) (evt event.Event, ok bool, err error)
}

// TenantInput is one POST /v1/feedback request.
type TenantInput struct {
	TenantID       string
	UserID         string
	NotificationID string
	TaskID         string
	Signal         string
	SnoozeDuration string
	Reason         string
	IdempotencyKey string
}

// TenantService records what one person of an app integration did with a notification. A
// signal is only stored: it never creates an override, a preference or a mute, never changes
// an event and never reaches the pipeline, so a critical notification stays critical.
type TenantService struct {
	store  TenantStore
	events TenantEvents
	now    func() time.Time
}

// NewTenantService builds the service.
func NewTenantService(store TenantStore, events TenantEvents) *TenantService {
	return &TenantService{store: store, events: events, now: time.Now}
}

// WithClock replaces the clock; for tests.
func (s *TenantService) WithClock(now func() time.Time) *TenantService {
	s.now = now
	return s
}

// Record validates and stores one signal. With a notification id the event must belong to the
// tenant and person (ErrNotificationNotFound otherwise). With only a task id the signal is
// attributed to the person's latest notification for that task, or stored unattributed (no
// event id) when there is none. Errors that wrap ErrInvalid or tenant.ErrInvalid are
// validation errors whose text names the field and never repeats the value.
func (s *TenantService) Record(ctx context.Context, in TenantInput) error {
	in.Reason = event.StripNULString(in.Reason) // cannot be stored; identifiers are refused instead
	if err := validateTenantInput(in); err != nil {
		return err
	}
	fb := EventFeedback{
		UserID: in.UserID, Action: in.Signal, SnoozeDuration: in.SnoozeDuration, TaskID: in.TaskID,
		Reason: strings.TrimSpace(in.Reason), CreatedAt: s.now().UTC(),
	}
	if in.IdempotencyKey != "" {
		fb.ID = IdempotentID(in.TenantID, in.IdempotencyKey)
	} else {
		fb.ID = newID()
	}
	evt, ok, err := s.attribute(ctx, in)
	if err != nil {
		return err
	}
	if ok {
		fb.EventID, fb.Source, fb.EventType, fb.Repository = evt.ID, evt.Source, evt.EventType, evt.Repository
	} else if in.NotificationID != "" {
		return ErrNotificationNotFound
	}
	if _, err := s.store.AddTenant(ctx, in.TenantID, fb); err != nil {
		return fmt.Errorf("record tenant feedback: %w", err)
	}
	return nil
}

func (s *TenantService) attribute(ctx context.Context, in TenantInput) (event.Event, bool, error) {
	if in.NotificationID != "" {
		evt, ok, err := s.events.GetForRecipient(ctx, in.TenantID, in.UserID, in.NotificationID)
		if err != nil {
			return event.Event{}, false, fmt.Errorf("look up notification: %w", err)
		}
		return evt, ok, nil
	}
	evt, ok, err := s.events.LatestForTask(ctx, in.TenantID, in.UserID, in.TaskID)
	if err != nil {
		return event.Event{}, false, fmt.Errorf("look up notification for task: %w", err)
	}
	return evt, ok, nil
}

// IdempotentID maps a tenant and idempotency key to a feedback id: "f-" and the first 32 hex
// characters of SHA-256(tenantID, NUL, key). Console and Java feedback ids are 24 hex
// characters and never start with "f-".
func IdempotentID(tenantID, key string) string {
	sum := sha256.Sum256([]byte(tenantID + "\x00" + key))
	return idempotentIDPrefix + hex.EncodeToString(sum[:])[:idempotentIDHexLen]
}

func validateTenantInput(in TenantInput) error {
	if err := tenant.ValidateExternal(in.TenantID); err != nil {
		return err
	}
	if err := tenant.ValidateUserID(in.UserID); err != nil {
		return err
	}
	if in.NotificationID == "" && in.TaskID == "" {
		return fmt.Errorf("%w: notificationId or taskId is required", ErrInvalid)
	}
	if strings.ContainsRune(in.NotificationID, 0) {
		return fmt.Errorf("%w: notificationId must not contain U+0000", ErrInvalid)
	}
	if in.TaskID != "" && !validTaskID(in.TaskID) {
		return fmt.Errorf("%w: taskId must be 1 to %d printable characters", ErrInvalid, MaxTaskIDLength)
	}
	switch in.Signal {
	case SignalOpened, SignalActed, SignalDismissed, SignalSnoozed, SignalMuted:
	default:
		return fmt.Errorf("%w: signal must be opened, acted, dismissed, snoozed or muted", ErrInvalid)
	}
	switch {
	case in.Signal == SignalSnoozed && in.SnoozeDuration == "":
		return fmt.Errorf("%w: snoozeDuration is required for a snoozed signal", ErrInvalid)
	case in.Signal != SignalSnoozed && in.SnoozeDuration != "":
		return fmt.Errorf("%w: snoozeDuration only applies to a snoozed signal", ErrInvalid)
	case in.SnoozeDuration != "" && !snoozeDurationPattern.MatchString(in.SnoozeDuration):
		return fmt.Errorf("%w: snoozeDuration must be a number and a unit m, h or d, such as 30m, 2h or 1d", ErrInvalid)
	}
	if utf8.RuneCountInString(in.Reason) > MaxReasonLength {
		return fmt.Errorf("%w: reason must be at most %d characters", ErrInvalid, MaxReasonLength)
	}
	if in.IdempotencyKey != "" {
		if err := tenant.ValidateIdempotencyKey(in.IdempotencyKey); err != nil {
			return err
		}
	}
	return nil
}

func validTaskID(id string) bool {
	if n := utf8.RuneCountInString(id); n < 1 || n > MaxTaskIDLength {
		return false
	}
	for _, r := range id {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
