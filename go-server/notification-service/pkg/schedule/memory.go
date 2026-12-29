package schedule

import (
	"context"
	"sync"
	"time"
)

type lease struct {
	holder         string
	until, lastRun time.Time
}

// MemoryStore is the Store of one process. The service uses it without a database, and tests use it.
type MemoryStore struct {
	mu     sync.Mutex
	leases map[string]lease
	now    func() time.Time
}

// NewMemoryStore returns a store with no leases.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{leases: map[string]lease{}, now: time.Now}
}

// Acquire implements Store.
func (m *MemoryStore) Acquire(_ context.Context, name, holder string, ttl, minGap time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	l, known := m.leases[name]
	if known && (l.until.After(now) || l.lastRun.After(now.Add(-minGap))) {
		return false, nil
	}
	m.leases[name] = lease{holder: holder, until: now.Add(ttl), lastRun: now}
	return true, nil
}

// Release implements Store.
func (m *MemoryStore) Release(_ context.Context, name, holder string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, known := m.leases[name]; known && l.holder == holder {
		l.holder, l.until = "", m.now()
		m.leases[name] = l
	}
	return nil
}
