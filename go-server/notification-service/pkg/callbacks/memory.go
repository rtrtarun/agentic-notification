package callbacks

import (
	"context"
	"sync"
	"time"
)

// MemoryStore keeps callback URLs in memory, for runs without a database and for tests.
type MemoryStore struct {
	mu   sync.Mutex
	data map[string]Callback
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{data: map[string]Callback{}} }

// Put sets the tenant's URL. The same URL keeps its UpdatedAt.
func (m *MemoryStore) Put(ctx context.Context, tenantID, rawURL string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.data[tenantID]; ok && old.URL == rawURL {
		return nil
	}
	m.data[tenantID] = Callback{URL: rawURL, UpdatedAt: time.Now().UTC().Truncate(time.Microsecond)}
	return nil
}

// Get returns the tenant's callback, or ErrNotFound.
func (m *MemoryStore) Get(ctx context.Context, tenantID string) (Callback, error) {
	if err := ctx.Err(); err != nil {
		return Callback{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.data[tenantID]
	if !ok {
		return Callback{}, ErrNotFound
	}
	return c, nil
}

// Delete removes the tenant's callback.
func (m *MemoryStore) Delete(ctx context.Context, tenantID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, tenantID)
	return nil
}
