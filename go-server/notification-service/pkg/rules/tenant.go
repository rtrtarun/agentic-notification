package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

// ErrConflict means the tenant already has a different rule with the same name.
var ErrConflict = errors.New("a different rule with this name already exists")

// Limits on what one tenant's rules may contain.
const (
	// MaxTenantRules is per tenant. An app may register a few rules per workspace of its
	// own, so it is much higher than the console's limit.
	MaxTenantRules     = 1000
	maxTenantName      = 200
	maxMatchEntries    = 20
	maxEventTypes      = 20
	maxPayloadFields   = 10
	maxPayloadValue    = 200
	tenantRuleIDPrefix = "tr-"
)

// Channels a tenant rule may name. in_app is the person's feed; digest holds the event for
// their digest.
const (
	ChannelEmail  = "email"
	ChannelSlack  = "slack"
	ChannelInApp  = "in_app"
	ChannelDigest = "digest"
)

var (
	payloadFieldPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-]{0,99}$`)
	tenantRuleIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

// TenantStore keeps tenants' rules. Every method takes the tenant explicitly, so a missed
// filter fails a test instead of showing one tenant another's rules.
type TenantStore interface {
	// List returns the tenant's rules in evaluation order: oldest first.
	List(ctx context.Context, tenantID string) ([]policy.TenantRule, error)
	// Insert appends the rule. It reports false, storing nothing, when the rule's tenant
	// already has a rule with that name.
	Insert(ctx context.Context, rule policy.TenantRule) (bool, error)
	// Delete removes the tenant's rule. It reports false when that tenant has no such rule.
	Delete(ctx context.Context, tenantID, id string) (bool, error)
}

// TenantService manages the rules app integrations register, one list per tenant. These
// are separate from the console's rules: neither can list, change or delete the other.
type TenantService struct {
	store TenantStore
	newID func() string
	mu    sync.Mutex // serialises the duplicate and limit checks with the insert
}

// NewTenantService returns a service over store.
func NewTenantService(store TenantStore) *TenantService {
	return &TenantService{store: store, newID: func() string { return tenantRuleIDPrefix + randomID() }}
}

// List returns the tenant's rules in evaluation order.
func (s *TenantService) List(ctx context.Context, tenantID string) ([]policy.TenantRule, error) {
	if err := tenant.ValidateExternal(tenantID); err != nil {
		return nil, err
	}
	return s.store.List(ctx, tenantID)
}

// Create validates and appends a rule. Creating a rule identical to one the tenant already
// has under that name returns the stored rule, so a caller that lost the first answer can
// safely repeat the call. A different rule under a taken name is ErrConflict.
func (s *TenantService) Create(ctx context.Context, in policy.TenantRule) (policy.TenantRule, error) {
	rule, err := normaliseTenantRule(in)
	if err != nil {
		return policy.TenantRule{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, err := s.store.List(ctx, rule.TenantID)
	if err != nil {
		return policy.TenantRule{}, err
	}
	if found, ok, err := sameNamed(existing, rule); ok || err != nil {
		return found, err
	}
	if len(existing) >= MaxTenantRules {
		return policy.TenantRule{}, fmt.Errorf("%w: at most %d rules per tenant", ErrInvalid, MaxTenantRules)
	}
	rule.ID = s.newID()
	inserted, err := s.store.Insert(ctx, rule)
	if err != nil {
		return policy.TenantRule{}, err
	}
	if inserted {
		return rule, nil
	}
	// Another replica took the name between the check and the insert.
	if existing, err = s.store.List(ctx, rule.TenantID); err != nil {
		return policy.TenantRule{}, err
	}
	if found, ok, err := sameNamed(existing, rule); ok || err != nil {
		return found, err
	}
	return policy.TenantRule{}, ErrConflict
}

// Delete removes the tenant's rule. Another tenant's rule is ErrNotFound, exactly like an
// unknown id.
func (s *TenantService) Delete(ctx context.Context, tenantID, id string) error {
	if err := tenant.ValidateExternal(tenantID); err != nil {
		return err
	}
	if !tenantRuleIDPattern.MatchString(id) {
		return ErrNotFound
	}
	deleted, err := s.store.Delete(ctx, tenantID, id)
	if err != nil {
		return err
	}
	if !deleted {
		return ErrNotFound
	}
	return nil
}

// sameNamed looks for a stored rule with the new rule's name. The second result is true
// when it is identical; the error is ErrConflict when it differs.
func sameNamed(existing []policy.TenantRule, rule policy.TenantRule) (policy.TenantRule, bool, error) {
	for _, other := range existing {
		if other.Name != rule.Name {
			continue
		}
		a, b := other, rule
		a.ID, b.ID = "", ""
		// JSON writes map keys in order, so equal rules encode to equal bytes.
		aj, aerr := json.Marshal(a)
		bj, berr := json.Marshal(b)
		if err := errors.Join(aerr, berr); err != nil {
			return policy.TenantRule{}, false, err
		}
		if string(aj) != string(bj) {
			return policy.TenantRule{}, false, ErrConflict
		}
		return other, true, nil
	}
	return policy.TenantRule{}, false, nil
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// normaliseTenantRule validates a rule from the API. Errors name the field and never repeat
// a payload value.
func normaliseTenantRule(in policy.TenantRule) (policy.TenantRule, error) {
	r := in
	r.ID = ""
	if err := tenant.ValidateExternal(r.TenantID); err != nil {
		return r, err
	}
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" || utf8.RuneCountInString(r.Name) > maxTenantName || hasControl(r.Name) {
		return r, invalidf("name is required, at most %d characters, with no control characters", maxTenantName)
	}
	switch r.AttentionClass {
	case "", event.AttentionCritical, event.AttentionStandard, event.AttentionBackground:
	default:
		return r, invalidf("attentionClass must be critical, standard or background")
	}
	if len(r.MatchAny) == 0 || len(r.MatchAny) > maxMatchEntries {
		return r, invalidf("matchAny needs 1 to %d entries", maxMatchEntries)
	}
	r.MatchAny = append([]policy.TenantMatch(nil), r.MatchAny...)
	for i := range r.MatchAny {
		m, err := normaliseMatch(r.MatchAny[i])
		if err != nil {
			return r, invalidf("matchAny[%d]: %s", i, err.Error())
		}
		if r.AttentionClass == event.AttentionCritical && !m.HasCondition() {
			return r, invalidf("matchAny[%d] of a critical rule needs eventTypes or payloadMatch that does not match everything", i)
		}
		r.MatchAny[i] = m
	}
	seen := map[string]bool{}
	for _, c := range r.Channels {
		switch c {
		case ChannelEmail, ChannelSlack, ChannelInApp, ChannelDigest:
		default:
			return r, invalidf("channels may only contain email, slack, in_app and digest")
		}
		if seen[c] {
			return r, invalidf("channel %q is listed twice", c)
		}
		seen[c] = true
	}
	// Empty and missing lists are the same rule.
	if len(r.Channels) == 0 {
		r.Channels = nil
	} else {
		r.Channels = append([]string(nil), r.Channels...)
	}
	return r, nil
}

func normaliseMatch(in policy.TenantMatch) (policy.TenantMatch, error) {
	var out policy.TenantMatch
	if len(in.EventTypes) > maxEventTypes {
		return out, fmt.Errorf("eventTypes may list at most %d types", maxEventTypes)
	}
	for _, t := range in.EventTypes {
		if t == "" || utf8.RuneCountInString(t) > maxPattern || hasControl(t) || policy.ValidatePattern(t) != nil {
			return out, fmt.Errorf("every event type must be a name or pattern of at most %d characters", maxPattern)
		}
		out.EventTypes = append(out.EventTypes, t)
	}
	if len(in.PayloadMatch) > maxPayloadFields {
		return out, fmt.Errorf("payloadMatch may name at most %d fields", maxPayloadFields)
	}
	for field, value := range in.PayloadMatch {
		if !payloadFieldPattern.MatchString(field) {
			return out, errors.New("payloadMatch fields must be dotted names such as priority or metadata.attempt")
		}
		switch v := value.(type) {
		case string:
			if utf8.RuneCountInString(v) > maxPayloadValue || strings.ContainsRune(v, 0) {
				return out, fmt.Errorf("payloadMatch.%s must be text of at most %d characters", field, maxPayloadValue)
			}
		case bool:
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return out, fmt.Errorf("payloadMatch.%s must be a finite number", field)
			}
		default:
			return out, fmt.Errorf("payloadMatch.%s must be a string, number or boolean", field)
		}
		if out.PayloadMatch == nil {
			out.PayloadMatch = map[string]any{}
		}
		out.PayloadMatch[field] = value
	}
	return out, nil
}

func hasControl(s string) bool { return strings.IndexFunc(s, unicode.IsControl) >= 0 }
