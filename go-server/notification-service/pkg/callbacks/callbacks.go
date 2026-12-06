// Package callbacks lets an app register where the platform calls it back, and sends those
// calls: a signed JSON POST, retried on the delivery queue (milestone 40b-2).
//
// The URL is held per tenant and read when a call is sent. Calls go only to an https host on
// ACTIONS_CALLBACK_ALLOWED_HOSTS, and never to a private address. Nothing here logs or returns
// the URL path, the body, the signature or the signing secret.
package callbacks

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/agentpulse/notification-service/pkg/tenant"
)

// MaxURLLen is the longest callback URL accepted.
const MaxURLLen = 2048

// ErrNotFound means the tenant has no callback URL set.
var ErrNotFound = errors.New("callback not set")

// ValidationError names the field that was refused. It never repeats the value.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return fmt.Sprintf("%s: %s", e.Field, e.Message) }

// Callback is a tenant's registered callback URL.
type Callback struct {
	URL       string    `json:"url"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Store keeps one callback URL per tenant. Every method takes the tenant explicitly.
type Store interface {
	// Put sets the tenant's URL. Putting the URL already stored changes nothing, UpdatedAt included.
	Put(ctx context.Context, tenantID, rawURL string) error
	// Get returns ErrNotFound when the tenant has no URL.
	Get(ctx context.Context, tenantID string) (Callback, error)
	// Delete removes the URL. Deleting a missing URL is not an error.
	Delete(ctx context.Context, tenantID string) error
}

// Policy is the rule a callback URL must meet.
type Policy struct {
	// AllowedHosts are exact host names or "*.suffix" patterns, compared in lower case. Empty
	// refuses every URL.
	AllowedHosts []string
	// AllowInsecure also accepts http. For local development only.
	AllowInsecure bool
}

// Validate checks rawURL: at most MaxURLLen characters, https (http when AllowInsecure), a host on
// the allow-list, no user info and no fragment. The error names the field, never the value.
func (p Policy) Validate(rawURL string) error {
	if rawURL == "" {
		return &ValidationError{"url", "is required"}
	}
	if len(rawURL) > MaxURLLen {
		return &ValidationError{"url", fmt.Sprintf("must be at most %d characters", MaxURLLen)}
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return &ValidationError{"url", "must be an absolute https url"}
	}
	if u.Scheme != "https" && (!p.AllowInsecure || u.Scheme != "http") {
		return &ValidationError{"url", "must use https"}
	}
	if u.User != nil {
		return &ValidationError{"url", "must not contain user info"}
	}
	if u.Fragment != "" || strings.Contains(rawURL, "#") {
		return &ValidationError{"url", "must not contain a fragment"}
	}
	if !hostAllowed(strings.ToLower(u.Hostname()), p.AllowedHosts) {
		return &ValidationError{"url", "host is not allowed (see ACTIONS_CALLBACK_ALLOWED_HOSTS)"}
	}
	return nil
}

// hostAllowed has the matching of the webhook allow-list: equal, or "*.suffix".
func hostAllowed(host string, patterns []string) bool {
	for _, pat := range patterns {
		pat = strings.ToLower(strings.TrimSpace(pat))
		if pat == "" {
			continue
		}
		if pat == host || (strings.HasPrefix(pat, "*.") && strings.HasSuffix(host, pat[1:])) {
			return true
		}
	}
	return false
}

// Host returns the lower-case host of a callback URL, for the audit trail; "" when unparseable.
func Host(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// Service validates and stores callback URLs.
type Service struct {
	store  Store
	policy Policy
}

// NewService returns a Service over store that accepts the URLs policy allows.
func NewService(store Store, policy Policy) *Service {
	return &Service{store: store, policy: policy}
}

// Set validates the tenant id and URL, stores it and returns what is stored. Repeating the same
// call changes nothing.
func (s *Service) Set(ctx context.Context, tenantID, rawURL string) (Callback, error) {
	if err := tenant.ValidateExternal(tenantID); err != nil {
		return Callback{}, err
	}
	if err := s.policy.Validate(rawURL); err != nil {
		return Callback{}, err
	}
	if err := s.store.Put(ctx, tenantID, rawURL); err != nil {
		return Callback{}, fmt.Errorf("store callback: %w", err)
	}
	return s.store.Get(ctx, tenantID)
}

// Get returns the tenant's callback, or ErrNotFound.
func (s *Service) Get(ctx context.Context, tenantID string) (Callback, error) {
	if err := tenant.ValidateExternal(tenantID); err != nil {
		return Callback{}, err
	}
	return s.store.Get(ctx, tenantID)
}

// Delete removes the tenant's callback.
func (s *Service) Delete(ctx context.Context, tenantID string) error {
	if err := tenant.ValidateExternal(tenantID); err != nil {
		return err
	}
	return s.store.Delete(ctx, tenantID)
}
