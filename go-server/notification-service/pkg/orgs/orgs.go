// Package orgs holds the hosted workspaces (milestone 50, MVP path): organisations, the console
// tenant of each organisation, and the API keys of an organisation.
//
// An organisation is the access boundary. Each hosted organisation has one console tenant. Its
// internal id (`~` and 26 base32 characters) is the value that the tenant_id columns hold for the
// rows of the workspace. A `~` id is never a valid external tenant id and is never `default`.
//
// The deployment's own workspace is organisation `default` with tenant `default`. It has no rows
// here. The env API_KEY and the people of the deployment use it, as before.
package orgs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Organisation statuses.
const (
	StatusActive    = "active"
	StatusSuspended = "suspended"
)

// KindConsole is the kind of the console tenant of an organisation.
const KindConsole = "console"

// ConsoleExternalID is the external id of the console tenant of each hosted organisation.
const ConsoleExternalID = "console"

// KeyPrefix starts every organisation API key. The env API_KEY never needs it.
const KeyPrefix = "ak_"

const (
	maxName = 100
	// idChars is the number of random base32 characters in an id.
	idChars = 26
	// keyPrefixChars is the number of characters of the public part of a key.
	keyPrefixChars = 8
	// keySecretBytes is the entropy of the secret part of a key.
	keySecretBytes = 32
	// TouchInterval is the shortest time between two writes of last_used_at for one key.
	TouchInterval = time.Minute
)

var (
	// ErrNotFound means the organisation or key is not known, or belongs to another organisation.
	ErrNotFound = errors.New("not found")
	// ErrInvalid wraps every validation failure. Its message names the field and is safe to show.
	ErrInvalid = errors.New("invalid")
	// ErrHostedModeOff means HOSTED_MODE is off, so hosted organisations cannot be made.
	ErrHostedModeOff = errors.New("hosted mode is off")
	// ErrBadKey covers an unknown key, a revoked key, a key of a suspended organisation and a
	// malformed key. The caller gets one answer for all of them.
	ErrBadKey = errors.New("missing or invalid api key")
)

// lowerBase32 has no padding and gives lower-case text, which is safe in ids and keys.
var lowerBase32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// Org is one hosted organisation.
type Org struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	Plan      string    `json:"plan"`
	CreatedAt time.Time `json:"createdAt"`
}

// Tenant maps an external id of an organisation to the internal id in the tenant_id columns.
type Tenant struct {
	ID         string    `json:"id"`
	OrgID      string    `json:"orgId"`
	ExternalID string    `json:"externalId"`
	Kind       string    `json:"kind"`
	CreatedAt  time.Time `json:"createdAt"`
}

// APIKey is one organisation key. The secret is never stored; only its SHA-256 is.
type APIKey struct {
	ID         string     `json:"id"`
	OrgID      string     `json:"orgId"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	TenantID   string     `json:"-"`
	CreatedBy  string     `json:"createdBy"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
}

// Changes are the fields of an organisation that an operator can change. A nil field stays.
type Changes struct {
	Name   *string `json:"name,omitempty"`
	Status *string `json:"status,omitempty"`
}

// Store keeps organisations, tenants and keys. Every method takes the organisation explicitly
// where a row belongs to one, so one organisation never reads or changes the rows of another.
type Store interface {
	// CreateOrg saves the organisation and its console tenant together.
	CreateOrg(ctx context.Context, org Org, console Tenant) error
	GetOrg(ctx context.Context, id string) (Org, error)
	ListOrgs(ctx context.Context) ([]Org, error)
	UpdateOrg(ctx context.Context, id string, c Changes) (Org, error)
	// ConsoleTenant returns the console tenant of the organisation.
	ConsoleTenant(ctx context.Context, orgID string) (Tenant, error)
	CreateKey(ctx context.Context, key APIKey, hash string) error
	// KeyByHash returns the key with that hash, revoked or not.
	KeyByHash(ctx context.Context, hash string) (APIKey, error)
	ListKeys(ctx context.Context, orgID string) ([]APIKey, error)
	// RevokeKey revokes a key of that organisation. A key of another organisation is ErrNotFound.
	// A key that is already revoked keeps its first revocation time.
	RevokeKey(ctx context.Context, orgID, keyID string, at time.Time) error
	TouchKey(ctx context.Context, keyID string, at time.Time) error
	// CreateOrgForMember saves an organisation, its console tenant and its first member in one
	// step, while fewer than limit memberships exist. At the limit it saves nothing and returns
	// ErrSignupFull.
	CreateOrgForMember(ctx context.Context, org Org, console Tenant, m Membership, limit int) error
	// MembershipOf returns the membership of a person, or ErrNotFound.
	MembershipOf(ctx context.Context, userID string) (Membership, error)
	// CountMembers returns the number of memberships.
	CountMembers(ctx context.Context) (int, error)
}

// Principal is what an organisation key resolves to.
type Principal struct {
	OrgID    string
	TenantID string
	KeyID    string
}

// Service creates organisations and keys, and resolves keys.
type Service struct {
	store  Store
	now    func() time.Time
	random io.Reader
	hosted bool

	mu      sync.Mutex
	touched map[string]time.Time
}

// NewService returns a service. hosted is HOSTED_MODE; while it is false no organisation can be made.
func NewService(store Store, now func() time.Time, hosted bool) *Service {
	return &Service{store: store, now: now, random: rand.Reader, hosted: hosted, touched: map[string]time.Time{}}
}

// WithRandom replaces the source of random bytes (tests only).
func (s *Service) WithRandom(r io.Reader) *Service {
	s.random = r
	return s
}

// Hosted reports whether HOSTED_MODE is on.
func (s *Service) Hosted() bool { return s.hosted }

// CreateOrg makes an organisation and its console tenant.
func (s *Service) CreateOrg(ctx context.Context, name string) (Org, Tenant, error) {
	if !s.hosted {
		return Org{}, Tenant{}, ErrHostedModeOff
	}
	name, err := validName(name)
	if err != nil {
		return Org{}, Tenant{}, err
	}
	org, console, err := s.newOrg(name)
	if err != nil {
		return Org{}, Tenant{}, err
	}
	if err := s.store.CreateOrg(ctx, org, console); err != nil {
		return Org{}, Tenant{}, fmt.Errorf("create organisation: %w", err)
	}
	return org, console, nil
}

// newOrg gives a new active organisation and its console tenant, with random ids. It saves nothing.
func (s *Service) newOrg(name string) (Org, Tenant, error) {
	orgID, err := s.randomText(idChars)
	if err != nil {
		return Org{}, Tenant{}, err
	}
	tenantID, err := s.randomText(idChars)
	if err != nil {
		return Org{}, Tenant{}, err
	}
	at := s.now().UTC()
	org := Org{ID: "org_" + orgID, Name: name, Status: StatusActive, Plan: "free", CreatedAt: at}
	console := Tenant{ID: "~" + tenantID, OrgID: org.ID, ExternalID: ConsoleExternalID, Kind: KindConsole, CreatedAt: at}
	return org, console, nil
}

// GetOrg returns one organisation.
func (s *Service) GetOrg(ctx context.Context, id string) (Org, error) { return s.store.GetOrg(ctx, id) }

// ListOrgs returns every hosted organisation, newest first.
func (s *Service) ListOrgs(ctx context.Context) ([]Org, error) { return s.store.ListOrgs(ctx) }

// ConsoleTenant returns the console tenant of an organisation.
func (s *Service) ConsoleTenant(ctx context.Context, orgID string) (Tenant, error) {
	return s.store.ConsoleTenant(ctx, orgID)
}

// UpdateOrg changes the name or status of an organisation.
func (s *Service) UpdateOrg(ctx context.Context, id string, c Changes) (Org, error) {
	if c.Name != nil {
		name, err := validName(*c.Name)
		if err != nil {
			return Org{}, err
		}
		c.Name = &name
	}
	if c.Status != nil && *c.Status != StatusActive && *c.Status != StatusSuspended {
		return Org{}, fmt.Errorf("%w: status must be active or suspended", ErrInvalid)
	}
	return s.store.UpdateOrg(ctx, id, c)
}

// CreateKey makes a key for the console tenant of the organisation. It returns the key once; the
// store keeps only its hash.
func (s *Service) CreateKey(ctx context.Context, orgID, name, createdBy string) (APIKey, string, error) {
	name, err := validName(name)
	if err != nil {
		return APIKey{}, "", err
	}
	org, err := s.store.GetOrg(ctx, orgID)
	if err != nil {
		return APIKey{}, "", err
	}
	console, err := s.store.ConsoleTenant(ctx, org.ID)
	if err != nil {
		return APIKey{}, "", err
	}
	id, err := s.randomText(idChars)
	if err != nil {
		return APIKey{}, "", err
	}
	prefix, err := s.randomText(keyPrefixChars)
	if err != nil {
		return APIKey{}, "", err
	}
	secret := make([]byte, keySecretBytes)
	if _, err := io.ReadFull(s.random, secret); err != nil {
		return APIKey{}, "", fmt.Errorf("read random bytes: %w", err)
	}
	full := KeyPrefix + prefix + "_" + lowerBase32.EncodeToString(secret)
	key := APIKey{ID: "key_" + id, OrgID: org.ID, Name: name, Prefix: KeyPrefix + prefix, TenantID: console.ID, CreatedBy: createdBy, CreatedAt: s.now().UTC()}
	if err := s.store.CreateKey(ctx, key, HashKey(full)); err != nil {
		return APIKey{}, "", fmt.Errorf("create key: %w", err)
	}
	return key, full, nil
}

// ListKeys returns the keys of an organisation, with no secrets.
func (s *Service) ListKeys(ctx context.Context, orgID string) ([]APIKey, error) {
	if _, err := s.store.GetOrg(ctx, orgID); err != nil {
		return nil, err
	}
	return s.store.ListKeys(ctx, orgID)
}

// RevokeKey revokes a key of the organisation at once.
func (s *Service) RevokeKey(ctx context.Context, orgID, keyID string) error {
	return s.store.RevokeKey(ctx, orgID, keyID, s.now().UTC())
}

// Authenticate resolves an organisation key. Every failure is ErrBadKey, apart from a store error.
func (s *Service) Authenticate(ctx context.Context, key string) (Principal, error) {
	if !LooksLikeKey(key) {
		return Principal{}, ErrBadKey
	}
	k, err := s.store.KeyByHash(ctx, HashKey(key))
	if errors.Is(err, ErrNotFound) {
		return Principal{}, ErrBadKey
	}
	if err != nil {
		return Principal{}, fmt.Errorf("find key: %w", err)
	}
	if k.RevokedAt != nil || k.TenantID == "" {
		return Principal{}, ErrBadKey
	}
	org, err := s.store.GetOrg(ctx, k.OrgID)
	if errors.Is(err, ErrNotFound) {
		return Principal{}, ErrBadKey
	}
	if err != nil {
		return Principal{}, fmt.Errorf("find organisation: %w", err)
	}
	if org.Status != StatusActive {
		return Principal{}, ErrBadKey
	}
	s.touch(ctx, k)
	return Principal{OrgID: k.OrgID, TenantID: k.TenantID, KeyID: k.ID}, nil
}

// touch writes last_used_at at most once in TouchInterval for each key. A failure is ignored:
// the time is only for display.
func (s *Service) touch(ctx context.Context, k APIKey) {
	at := s.now().UTC()
	s.mu.Lock()
	last, ok := s.touched[k.ID]
	if !ok && k.LastUsedAt != nil {
		last, ok = *k.LastUsedAt, true
	}
	if ok && at.Sub(last) < TouchInterval {
		s.mu.Unlock()
		return
	}
	s.touched[k.ID] = at
	s.mu.Unlock()
	_ = s.store.TouchKey(ctx, k.ID, at)
}

// HashKey is the hex SHA-256 of a key, the only form that the store keeps.
func HashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// LooksLikeKey reports whether the text has the form of an organisation key.
func LooksLikeKey(key string) bool {
	rest, ok := strings.CutPrefix(key, KeyPrefix)
	if !ok {
		return false
	}
	prefix, secret, ok := strings.Cut(rest, "_")
	return ok && len(prefix) == keyPrefixChars && len(secret) > 0 && len(secret) <= 128
}

// IsHostedTenant reports whether a tenant id belongs to a hosted organisation.
func IsHostedTenant(tenantID string) bool { return strings.HasPrefix(tenantID, "~") }

func (s *Service) randomText(chars int) (string, error) {
	buf := make([]byte, (chars*5+7)/8)
	if _, err := io.ReadFull(s.random, buf); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return lowerBase32.EncodeToString(buf)[:chars], nil
}

func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxName || !utf8.ValidString(name) {
		return "", fmt.Errorf("%w: name must have 1 to %d characters", ErrInvalid, maxName)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", fmt.Errorf("%w: name must not contain control characters", ErrInvalid)
		}
	}
	return name, nil
}
