package agents

import (
	"context"
	"sort"
	"sync"
	"time"
)

type key struct{ tenantID, name string }

// MemoryStore keeps registrations in this process. It is used without a database and in tests.
type MemoryStore struct {
	mu     sync.Mutex
	agents map[key]Agent
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore { return &MemoryStore{agents: map[key]Agent{}} }

// List implements Store.
func (m *MemoryStore) List(ctx context.Context, tenantID string) ([]Agent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Agent
	for k, a := range m.agents {
		if k.tenantID == tenantID {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Get implements Store.
func (m *MemoryStore) Get(ctx context.Context, tenantID, name string) (Agent, error) {
	if err := ctx.Err(); err != nil {
		return Agent{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.agents[key{tenantID, name}]
	if !ok {
		return Agent{}, ErrNotFound
	}
	return a, nil
}

// Upsert implements Store.
func (m *MemoryStore) Upsert(ctx context.Context, tenantID, name string, c Changes, actor string, at time.Time) (Agent, bool, error) {
	if err := ctx.Err(); err != nil {
		return Agent{}, false, err
	}
	at = at.UTC().Truncate(time.Microsecond)
	m.mu.Lock()
	defer m.mu.Unlock()
	a, exists := m.agents[key{tenantID, name}]
	if !exists {
		a = Agent{Name: name, Status: StatusActive, CreatedBy: actor, CreatedAt: at}
	}
	set := func(dst, value *string) {
		if value != nil {
			*dst = *value
		}
	}
	set(&a.DisplayName, c.DisplayName)
	set(&a.Owner, c.Owner)
	set(&a.Team, c.Team)
	set(&a.Description, c.Description)
	set(&a.Status, c.Status)
	a.UpdatedAt = at
	m.agents[key{tenantID, name}] = a
	return a, !exists, nil
}

// Delete implements Store.
func (m *MemoryStore) Delete(ctx context.Context, tenantID, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.agents[key{tenantID, name}]; !ok {
		return ErrNotFound
	}
	delete(m.agents, key{tenantID, name})
	return nil
}
