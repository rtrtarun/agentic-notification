package contacts

import (
	"context"
	"sync"
	"time"
)

type key struct{ tenantID, userID string }

// MemoryStore keeps contacts in memory, for runs without a database and for tests.
type MemoryStore struct {
	mu   sync.Mutex
	data map[key]Contact
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{data: map[key]Contact{}} }

// Put replaces the person's contact. Writing an identical contact keeps its UpdatedAt.
func (m *MemoryStore) Put(ctx context.Context, tenantID, userID string, c Contact) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := key{tenantID, userID}
	if old, ok := m.data[k]; ok && sameAddresses(old, c) {
		return nil
	}
	c.UpdatedAt = time.Now().UTC()
	m.data[k] = c
	return nil
}

// Get returns the person's contact, or ErrNotFound.
func (m *MemoryStore) Get(ctx context.Context, tenantID, userID string) (Contact, error) {
	if err := ctx.Err(); err != nil {
		return Contact{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.data[key{tenantID, userID}]
	if !ok {
		return Contact{}, ErrNotFound
	}
	return c, nil
}

// Delete removes the person's contact.
func (m *MemoryStore) Delete(ctx context.Context, tenantID, userID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key{tenantID, userID})
	return nil
}

func sameAddresses(a, b Contact) bool {
	return a.Email == b.Email && a.SlackUserID == b.SlackUserID && a.Phone == b.Phone
}
