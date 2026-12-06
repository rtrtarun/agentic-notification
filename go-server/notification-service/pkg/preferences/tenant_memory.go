package preferences

import (
	"context"
	"slices"
	"sync"
	"time"
)

type tenantKey struct{ tenantID, userID string }

// MemoryTenantStore keeps tenant preferences in process, for runs without a database and
// for tests.
type MemoryTenantStore struct {
	mu   sync.Mutex
	now  func() time.Time
	data map[tenantKey]TenantPreferences
}

// NewMemoryTenantStore returns an empty MemoryTenantStore.
func NewMemoryTenantStore() *MemoryTenantStore {
	return &MemoryTenantStore{
		now:  func() time.Time { return time.Now().UTC() },
		data: map[tenantKey]TenantPreferences{},
	}
}

// Put implements TenantStore. Writing identical preferences keeps their UpdatedAt.
func (m *MemoryTenantStore) Put(ctx context.Context, tenantID, userID string, p TenantPreferences) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tenantKey{tenantID, userID}
	if old, ok := m.data[k]; ok && sameTenantPreferences(old, p) {
		return nil
	}
	stored := cloneTenantPreferences(p)
	stored.UpdatedAt = m.now()
	m.data[k] = stored
	return nil
}

// Get implements TenantStore.
func (m *MemoryTenantStore) Get(ctx context.Context, tenantID, userID string) (TenantPreferences, error) {
	if err := ctx.Err(); err != nil {
		return TenantPreferences{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.data[tenantKey{tenantID, userID}]
	if !ok {
		return TenantPreferences{}, ErrTenantNotFound
	}
	return cloneTenantPreferences(p), nil
}

// Delete implements TenantStore.
func (m *MemoryTenantStore) Delete(ctx context.Context, tenantID, userID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, tenantKey{tenantID, userID})
	return nil
}

// cloneTenantPreferences copies p so callers never share its slices or quiet hours with
// the store.
func cloneTenantPreferences(p TenantPreferences) TenantPreferences {
	out := TenantPreferences{UpdatedAt: p.UpdatedAt, MutedEventTypes: append([]string{}, p.MutedEventTypes...)}
	if p.QuietHours != nil {
		q := *p.QuietHours
		out.QuietHours = &q
	}
	return out
}

func sameTenantPreferences(a, b TenantPreferences) bool {
	if (a.QuietHours == nil) != (b.QuietHours == nil) {
		return false
	}
	if a.QuietHours != nil && *a.QuietHours != *b.QuietHours {
		return false
	}
	return slices.Equal(a.MutedEventTypes, b.MutedEventTypes)
}
