package actions

import (
	"context"
	"fmt"
	"sync"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

// MemoryStore marks tokens used in memory, for runs without a database and for tests. One lock
// covers the check, the mark, the enqueue and the feedback write, so concurrent redeems of one
// token cannot both succeed.
type MemoryStore struct {
	mu    sync.Mutex
	used  map[string]string
	queue delivery.Store
	fb    feedback.TenantStore
}

// NewMemoryStore returns a store that queues jobs on queue and records signals on fb.
func NewMemoryStore(queue delivery.Store, fb feedback.TenantStore) *MemoryStore {
	return &MemoryStore{used: map[string]string{}, queue: queue, fb: fb}
}

// Redeem implements Store. If the job or the signal cannot be written the mark is removed, so the
// link still works. Both writes are idempotent (a repeated job or signal id is reported, not an
// error), so the retry that follows converges on one job and one signal.
func (m *MemoryStore) Redeem(ctx context.Context, use Use, job delivery.Job, fb feedback.EventFeedback) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.used[use.TokenHash]; ok {
		return false, nil
	}
	m.used[use.TokenHash] = use.TenantID
	if _, err := m.queue.Enqueue(ctx, job); err != nil {
		delete(m.used, use.TokenHash)
		return false, fmt.Errorf("enqueue callback: %w", err)
	}
	if _, err := m.fb.AddTenant(ctx, use.TenantID, fb); err != nil {
		delete(m.used, use.TokenHash)
		return false, fmt.Errorf("record action feedback: %w", err)
	}
	return true, nil
}

// Used implements Store.
func (m *MemoryStore) Used(ctx context.Context, tenantID, tokenHash string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.used[tokenHash]
	return ok && t == tenantID, nil
}
