package event

import (
	"context"
	"sort"
	"sync"
	"time"
)

// Repository persists events. Save is idempotent on Event.ID.
type Repository interface {
	Save(ctx context.Context, event Event) error
	// Exists reports whether an event with this ID was already saved.
	Exists(ctx context.Context, id string) (bool, error)
	// List returns the most recent events, oldest first, capped at DefaultListLimit.
	List(ctx context.Context) ([]Event, error)
}

// Purger deletes events older than a cutoff, enforcing the retention policy.
type Purger interface {
	DeleteOlderThan(ctx context.Context, cutoff time.Time) (int64, error)
}

// DefaultListLimit caps List so one call cannot load an unbounded table.
const DefaultListLimit = 1000

type InMemoryRepository struct {
	mu     sync.Mutex
	events []Event
	work   map[string]*workState
	// reservedUntil is the lease of each event that is being sent; now is its clock.
	reservedUntil map[string]time.Time
	now           func() time.Time
}

func NewInMemoryRepository() *InMemoryRepository {
	return &InMemoryRepository{}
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// The same order as the PostgreSQL repository (created_at, then id), so a run without a
	// database orders events stored at the same instant exactly as one with it does.
	// Tenant events are not part of the console's view, exactly as the PostgreSQL query filters them.
	out := make([]Event, 0, len(r.events))
	for _, e := range r.events {
		if e.IsDefaultTenant() {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > DefaultListLimit {
		out = out[len(out)-DefaultListLimit:]
	}
	return out, nil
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
