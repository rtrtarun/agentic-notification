// Package contacts is the directory an app integration fills in so the platform can reach a
// person: an email address, a Slack user id and a phone number, per tenant and user.
//
// Addresses are read at send time and never copied into delivery jobs.
package contacts

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"time"

	"github.com/agentpulse/notification-service/pkg/tenant"
)

const (
	maxEmailLen   = 254
	maxSlackIDLen = 32
)

var (
	slackUserPattern = regexp.MustCompile(`^[UW][A-Z0-9]+$`)
	phonePattern     = regexp.MustCompile(`^\+[1-9][0-9]{1,14}$`)
)

// ErrNotFound means the person has no contact stored.
var ErrNotFound = errors.New("contact not found")

// ValidationError names the field that was refused, so nothing is half-saved and the caller
// knows which value to fix.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return fmt.Sprintf("%s: %s", e.Field, e.Message) }

// Contact is how one person can be reached. An empty field means "not set".
type Contact struct {
	Email       string    `json:"email"`
	SlackUserID string    `json:"slackUserId"`
	Phone       string    `json:"phone"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
}

// Empty reports whether no way of reaching the person is set.
func (c Contact) Empty() bool { return c.Email == "" && c.SlackUserID == "" && c.Phone == "" }

// Validate checks every set field. The first bad field is returned as a *ValidationError.
func (c Contact) Validate() error {
	if c.Email != "" {
		if len(c.Email) > maxEmailLen {
			return &ValidationError{"email", fmt.Sprintf("must be at most %d characters", maxEmailLen)}
		}
		// ParseAddress accepts "Name <a@b>"; requiring the parsed address to equal the input
		// refuses display names and angle brackets.
		addr, err := mail.ParseAddress(c.Email)
		if err != nil || addr.Name != "" || addr.Address != c.Email {
			return &ValidationError{"email", "must be a plain address such as name@example.com, with no display name"}
		}
	}
	if c.SlackUserID != "" && (len(c.SlackUserID) > maxSlackIDLen || !slackUserPattern.MatchString(c.SlackUserID)) {
		return &ValidationError{"slackUserId", "must be a Slack user id such as U0123ABCD or W0123ABCD"}
	}
	if c.Phone != "" && !phonePattern.MatchString(c.Phone) {
		return &ValidationError{"phone", "must be in E.164 form such as +919876543210"}
	}
	return nil
}

// Store keeps contacts. Every method takes the tenant explicitly: a missed tenant filter
// must fail a test, not leak a person's address.
type Store interface {
	// Put replaces the person's whole contact.
	Put(ctx context.Context, tenantID, userID string, c Contact) error
	// Get returns ErrNotFound when the person has no contact.
	Get(ctx context.Context, tenantID, userID string) (Contact, error)
	// Delete removes the contact. Deleting a missing contact is not an error.
	Delete(ctx context.Context, tenantID, userID string) error
}

// Service validates ids and contacts, then stores them.
type Service struct{ store Store }

// NewService returns a Service backed by store.
func NewService(store Store) *Service { return &Service{store: store} }

// Replace validates and stores the person's whole contact. A contact with every field empty
// deletes the stored one. Repeating the same call changes nothing.
func (s *Service) Replace(ctx context.Context, tenantID, userID string, c Contact) error {
	if err := checkIDs(tenantID, userID); err != nil {
		return err
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if c.Empty() {
		return s.store.Delete(ctx, tenantID, userID)
	}
	return s.store.Put(ctx, tenantID, userID, c)
}

// Get returns the person's contact, or ErrNotFound.
func (s *Service) Get(ctx context.Context, tenantID, userID string) (Contact, error) {
	if err := checkIDs(tenantID, userID); err != nil {
		return Contact{}, err
	}
	return s.store.Get(ctx, tenantID, userID)
}

// Delete removes the person's contact.
func (s *Service) Delete(ctx context.Context, tenantID, userID string) error {
	if err := checkIDs(tenantID, userID); err != nil {
		return err
	}
	return s.store.Delete(ctx, tenantID, userID)
}

func checkIDs(tenantID, userID string) error {
	if err := tenant.ValidateExternal(tenantID); err != nil {
		return err
	}
	return tenant.ValidateUserID(userID)
}

// Address returns the person's address for a delivery channel: the email for "email", the
// Slack user id for "slack" and the phone number for "sms". It returns "" when the person has
// no contact, the field is unset or the channel has no address; only a store failure is an
// error. The dispatcher calls it when a job is sent, so a contact changed after a message was
// queued is the one used. Service satisfies the delivery package's Recipients interface
// without importing it.
func (s *Service) Address(ctx context.Context, tenantID, userID, channel string) (string, error) {
	c, err := s.store.Get(ctx, tenantID, userID)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read contact: %w", err)
	}
	switch channel {
	case "email":
		return c.Email, nil
	case "slack":
		return c.SlackUserID, nil
	case "sms":
		return c.Phone, nil
	}
	return "", nil
}
