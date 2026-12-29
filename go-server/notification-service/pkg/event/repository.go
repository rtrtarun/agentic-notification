package event

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/pagination"
)

// ErrNotFound is returned by Repository.Get when the console workspace has no event with this id.
// An event of another tenant is answered the same way.
var ErrNotFound = errors.New("event not found")

// PageQuery selects one page of the console workspace's events.
type PageQuery struct {
	// TraceID keeps only the events of one agent run. Empty keeps every event.
	TraceID string
	// Before keeps only the events strictly older than this position. Nil starts at the newest.
	Before *pagination.Cursor
	// Limit is the size of the page, at most DefaultListLimit. Below 1 the page is empty.
	Limit int
}

// Repository persists events. Save is idempotent on Event.ID.
type Repository interface {
	Save(ctx context.Context, event Event) error
	// Exists reports whether an event with this ID was already saved.
	Exists(ctx context.Context, id string) (bool, error)
	// List returns the most recent events, oldest first, capped at DefaultListLimit.
	List(ctx context.Context) ([]Event, error)
	// Get returns one event of the console workspace, however old, or ErrNotFound.
	Get(ctx context.Context, id string) (Event, error)
	// GetMany returns the console workspace's events among ids, each once and in no particular
	// order. An unknown id and another tenant's id are left out.
	GetMany(ctx context.Context, ids []string) ([]Event, error)
	// Page returns the console workspace's events newest first, ordered by creation time and
	// then by the bytes of the id, and reports whether older events remain.
	Page(ctx context.Context, q PageQuery) ([]Event, bool, error)

	// ReportReader serves traces, digests and integrations (report.go).
	ReportReader
	// AgentReader serves the agent registry (agents.go).
	AgentReader
}

// Purger deletes events older than a cutoff, enforcing the retention policy.
type Purger interface {
	DeleteOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

// DefaultListLimit caps List so one call cannot load an unbounded table.
const DefaultListLimit = 1000

type InMemoryRepository struct {
	// memoryData is shared by the repository and each view that ForTenant returns.
	*memoryData
	// tenant is the workspace that the console reads see. NewInMemoryRepository sets DefaultTenant.
	tenant string
}

// memoryData holds the events of every tenant.
type memoryData struct {
	mu     sync.Mutex
	events []Event
	work   map[string]*workState
	// reservedUntil is the lease of each event that is being sent; now is its clock.
	reservedUntil map[string]time.Time
	now           func() time.Time
}

func NewInMemoryRepository() *InMemoryRepository {
	return &InMemoryRepository{memoryData: &memoryData{}, tenant: DefaultTenant}
}

// ForTenant returns a view of the same events whose console reads see only workspace tenantID.
// tenantID is DefaultTenant or a hosted tenant id (IsHostedTenant).
func (r *InMemoryRepository) ForTenant(tenantID string) (*InMemoryRepository, error) {
	if err := checkWorkspaceTenant(tenantID); err != nil {
		return nil, err
	}
	return &InMemoryRepository{memoryData: r.memoryData, tenant: tenantID}, nil
}

// inView reports whether e belongs to the workspace that the console reads of r see.
func (r *InMemoryRepository) inView(e Event) bool {
	if r.tenant == DefaultTenant {
		return e.IsDefaultTenant()
	}
	return e.TenantID == r.tenant
}

func (r *InMemoryRepository) Save(ctx context.Context, evt Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := r.indexOf(evt.ID); i >= 0 {
		// A stale reservation is what a crashed send left behind; it is replaced, as in PostgreSQL.
		if !r.stale(r.events[i]) {
			return nil
		}
		r.remove(i)
	}
	evt.CreatedAt = storedTime(evt.CreatedAt)
	r.events = append(r.events, evt)
	if evt.AttentionPending {
		r.markPending(evt.ID)
	}
	return nil
}

func (r *InMemoryRepository) Exists(ctx context.Context, id string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Every tenant counts, as in PostgreSQL: an id is unique across the table.
	for _, existing := range r.events {
		if existing.ID == id {
			return true, nil
		}
	}
	return false, nil
}

func (r *InMemoryRepository) List(ctx context.Context) ([]Event, error) {
	// The same order as the PostgreSQL repository (created_at, then id), so a run without a
	// database orders events stored at the same instant exactly as one with it does.
	out, err := r.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	if len(out) > DefaultListLimit {
		out = out[len(out)-DefaultListLimit:]
	}
	return out, nil
}

// ListAll returns every event of the console workspace, however old, in List's order. Only the
// memory store has it: the stores that answer queries over all events use it instead of SQL.
func (r *InMemoryRepository) ListAll(ctx context.Context) ([]Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Tenant events are not part of the console's view, exactly as the PostgreSQL queries filter them.
	out := make([]Event, 0, len(r.events))
	for _, e := range r.events {
		if r.inView(e) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Get implements Repository.
func (r *InMemoryRepository) Get(ctx context.Context, id string) (Event, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := r.indexOf(id); i >= 0 && r.inView(r.events[i]) {
		return r.events[i], nil
	}
	return Event{}, ErrNotFound
}

// GetMany implements Repository.
func (r *InMemoryRepository) GetMany(ctx context.Context, ids []string) ([]Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Event
	for _, e := range r.events {
		if wanted[e.ID] && r.inView(e) {
			out = append(out, e)
		}
	}
	return out, nil
}

// Page implements Repository.
func (r *InMemoryRepository) Page(ctx context.Context, q PageQuery) ([]Event, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	limit := pageLimit(q.Limit)
	if limit == 0 {
		return nil, false, nil
	}
	r.mu.Lock()
	var out []Event
	for _, e := range r.events {
		if !r.inView(e) || (q.TraceID != "" && e.TraceID != q.TraceID) {
			continue
		}
		if q.Before != nil && !q.Before.Before(e.CreatedAt, e.ID) {
			continue
		}
		out = append(out, e)
	}
	r.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		return pagination.Newer(out[i].CreatedAt, out[i].ID, out[j].CreatedAt, out[j].ID)
	})
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// pageLimit is the page size Page uses for a requested limit.
func pageLimit(n int) int {
	return max(0, min(n, DefaultListLimit))
}

// Storable reports whether s can be the value of a stored text. PostgreSQL refuses U+0000 and
// invalid UTF-8 even in a comparison, so a lookup for such a value matches nothing instead.
func Storable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// uniqueStorable returns the ids that can match a stored event, each once.
func uniqueStorable(ids []string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	out = slices.Compact(out)
	return slices.DeleteFunc(out, func(id string) bool { return !Storable(id) })
}

// TenantDecision is the outcome stored for a tenant event: the two values POST /v1/notify
// answers with.
type TenantDecision struct {
	AttentionClass string
	Status         string
}

// TenantDecisionReader looks up the stored decision of one tenant event. It is separate from
// Repository, which stays a console store: the tenant is part of every lookup, so an event of
// another tenant is never found.
type TenantDecisionReader interface {
	// TenantDecision reports false when the tenant has no event with this id.
	TenantDecision(ctx context.Context, tenantID, id string) (TenantDecision, bool, error)
}

// TenantDecision implements TenantDecisionReader.
func (r *InMemoryRepository) TenantDecision(ctx context.Context, tenantID, id string) (TenantDecision, bool, error) {
	if err := ctx.Err(); err != nil {
		return TenantDecision{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events {
		if e.ID == id && e.TenantID == tenantID {
			d := TenantDecision{AttentionClass: e.AttentionClass}
			if e.DecisionState != nil {
				d.Status = e.DecisionState.Status
			}
			return d, true, nil
		}
	}
	return TenantDecision{}, false, nil
}

// storedTime is the creation time as every store keeps it: UTC, truncated to microseconds (the
// precision of PostgreSQL's timestamptz), and the current time when t is zero. The same value
// in both stores keeps anything derived from it, such as an action token's expiry, identical
// across stores and across a round trip.
func storedTime(t time.Time) time.Time {
	if t.IsZero() {
		t = time.Now()
	}
	return t.UTC().Truncate(time.Microsecond)
}
