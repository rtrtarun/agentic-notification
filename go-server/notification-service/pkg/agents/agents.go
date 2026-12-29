// Package agents is the agent registry (milestone 50b): the agents that report to a workspace,
// registered or only seen in events.
//
// The registry is only descriptive. Ingestion does not read it: the service handles the event of
// an unregistered or retired agent as it handles each other event.
package agents

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/event"
)

// Statuses of a registered agent.
const (
	StatusActive  = "active"
	StatusRetired = "retired"
)

// ActivityWindow is the time that the step counts, failure counts and worst class cover.
const ActivityWindow = 24 * time.Hour

const (
	// maxName is the limit of /api/events for agentName, and of the short text fields.
	maxName        = 100
	maxDescription = 500
)

// namePattern is the allow-list for the name of a registration: ASCII letters, digits, ".", "_"
// and "-", with a letter or digit first, and at most maxName characters (owner decision I3,
// 2026-12-28). /api/events accepts more names. Such an agent stays in the list, but it cannot be
// registered.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

var (
	// ErrNotFound means the agent is not known.
	ErrNotFound = errors.New("agent not found")
	// ErrInvalid wraps every validation failure. Its message names the field and is safe to show.
	ErrInvalid = errors.New("invalid agent")
)

// Agent is one registered agent.
type Agent struct {
	Name        string
	DisplayName string
	Owner       string
	Team        string
	Description string
	Status      string
	// CreatedBy is who registered the agent first.
	CreatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Changes are the fields that a registration sets. A nil field keeps the stored value. For a new
// agent, a nil field gives an empty text, and a nil status gives "active".
type Changes struct {
	DisplayName *string `json:"displayName"`
	Owner       *string `json:"owner"`
	Team        *string `json:"team"`
	Description *string `json:"description"`
	Status      *string `json:"status"`
}

// Store keeps registered agents. Each method works on one tenant only.
type Store interface {
	// List returns every registered agent of the tenant, in the byte order of the names.
	List(ctx context.Context, tenantID string) ([]Agent, error)
	// Get returns one registered agent, or ErrNotFound.
	Get(ctx context.Context, tenantID, name string) (Agent, error)
	// Upsert registers the agent or changes it in one step, and reports whether it is new.
	// at becomes UpdatedAt. actor and at become CreatedBy and CreatedAt of a new agent only.
	Upsert(ctx context.Context, tenantID, name string, c Changes, actor string, at time.Time) (Agent, bool, error)
	// Delete removes the registration, or returns ErrNotFound.
	Delete(ctx context.Context, tenantID, name string) error
}

// ActivityReader reads the agents that the events name. event.Repository satisfies it.
type ActivityReader interface {
	AgentActivity(ctx context.Context, tenantID, name string, since time.Time) ([]event.AgentActivity, error)
}

// Entry is one agent in the list: its registration, if it has one, and its activity.
type Entry struct {
	Name        string `json:"name"`
	Registered  bool   `json:"registered"`
	DisplayName string `json:"displayName"`
	Owner       string `json:"owner"`
	Team        string `json:"team"`
	// Status is empty for an agent that is not registered.
	Status string `json:"status,omitempty"`
	// LastSeenAt is nil for a registered agent that has no stored event.
	LastSeenAt  *time.Time `json:"lastSeenAt,omitempty"`
	Steps24h    int        `json:"steps24h"`
	Failures24h int        `json:"failures24h"`
	// WorstClass24h is empty when there is no step in the window.
	WorstClass24h string `json:"worstClass24h,omitempty"`
}

// Detail is one agent with its description.
type Detail struct {
	Entry
	Description string `json:"description"`
}

// Service lists and registers agents.
type Service struct {
	store    Store
	activity ActivityReader
	now      func() time.Time
}

// NewService builds a Service. now is the clock.
func NewService(store Store, activity ActivityReader, now func() time.Time) *Service {
	return &Service{store: store, activity: activity, now: now}
}

// List returns the registered and the discovered agents of the tenant, in the byte order of the names.
func (s *Service) List(ctx context.Context, tenantID string) ([]Entry, error) {
	registered, err := s.store.List(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list registered agents: %w", err)
	}
	seen, err := s.activity.AgentActivity(ctx, tenantID, "", s.now().Add(-ActivityWindow))
	if err != nil {
		return nil, fmt.Errorf("list discovered agents: %w", err)
	}
	return merge(registered, seen), nil
}

// Get returns one agent, or ErrNotFound when it is neither registered nor seen.
func (s *Service) Get(ctx context.Context, tenantID, name string) (Detail, error) {
	if !storable(name) {
		return Detail{}, ErrNotFound
	}
	agent, err := s.store.Get(ctx, tenantID, name)
	registered := err == nil
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Detail{}, fmt.Errorf("read registered agent: %w", err)
	}
	var list []Agent
	if registered {
		list = []Agent{agent}
	}
	return s.detail(ctx, tenantID, name, list)
}

// Register creates or changes a registration, and reports whether it is new. A name or a field
// that is not correct gives an error that wraps ErrInvalid.
func (s *Service) Register(ctx context.Context, tenantID, name string, c Changes, actor string) (Detail, bool, error) {
	if err := validate(name, &c); err != nil {
		return Detail{}, false, err
	}
	agent, created, err := s.store.Upsert(ctx, tenantID, name, c, actor, s.now().UTC())
	if err != nil {
		return Detail{}, false, fmt.Errorf("register agent: %w", err)
	}
	detail, err := s.detail(ctx, tenantID, name, []Agent{agent})
	return detail, created, err
}

// Delete removes a registration, or returns ErrNotFound. The stored events stay.
func (s *Service) Delete(ctx context.Context, tenantID, name string) error {
	if !storable(name) {
		return ErrNotFound
	}
	return s.store.Delete(ctx, tenantID, name)
}

func (s *Service) detail(ctx context.Context, tenantID, name string, registered []Agent) (Detail, error) {
	seen, err := s.activity.AgentActivity(ctx, tenantID, name, s.now().Add(-ActivityWindow))
	if err != nil {
		return Detail{}, fmt.Errorf("read agent activity: %w", err)
	}
	entries := merge(registered, seen)
	if len(entries) == 0 {
		return Detail{}, ErrNotFound
	}
	d := Detail{Entry: entries[0]}
	if len(registered) > 0 {
		d.Description = registered[0].Description
	}
	return d, nil
}

// merge joins registrations and activity on the exact name.
func merge(registered []Agent, seen []event.AgentActivity) []Entry {
	byName := make(map[string]*Entry, len(registered)+len(seen))
	for _, a := range registered {
		byName[a.Name] = &Entry{Name: a.Name, Registered: true, DisplayName: a.DisplayName, Owner: a.Owner, Team: a.Team, Status: a.Status}
	}
	for _, a := range seen {
		e := byName[a.Name]
		if e == nil {
			e = &Entry{Name: a.Name}
			byName[a.Name] = e
		}
		at := a.LastSeenAt
		e.LastSeenAt, e.Steps24h, e.Failures24h, e.WorstClass24h = &at, a.Steps, a.Failures, a.WorstClass
	}
	out := make([]Entry, 0, len(byName))
	for _, e := range byName {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// storable reports whether a name can be a stored name.
func storable(name string) bool {
	return name != "" && utf8.ValidString(name) && !strings.ContainsRune(name, 0)
}

// validate checks the name and the fields, and removes U+0000 from the fields.
func validate(name string, c *Changes) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("%w: name must have 1 to %d letters, digits, '.', '_' or '-', with a letter or digit first", ErrInvalid, maxName)
	}
	for _, f := range []struct {
		field string
		value **string
		limit int
	}{
		{"displayName", &c.DisplayName, maxName},
		{"owner", &c.Owner, maxName},
		{"team", &c.Team, maxName},
		{"description", &c.Description, maxDescription},
	} {
		if *f.value == nil {
			continue
		}
		clean := event.StripNULString(**f.value)
		if utf8.RuneCountInString(clean) > f.limit {
			return fmt.Errorf("%w: %s must have at most %d characters", ErrInvalid, f.field, f.limit)
		}
		*f.value = &clean
	}
	if c.Status != nil && *c.Status != StatusActive && *c.Status != StatusRetired {
		return fmt.Errorf("%w: status must be %s or %s", ErrInvalid, StatusActive, StatusRetired)
	}
	return nil
}
