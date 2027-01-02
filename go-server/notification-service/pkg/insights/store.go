package insights

import (
	"context"
	"time"

	"github.com/agentpulse/notification-service/pkg/inbox"
)

// Store reads the numbers of analytics and the newest rows of the activity feed.
// Every method reads the visible notifications of one workspace and never writes.
type Store interface {
	// Analytics computes the answer for range r, which ends at now, over every retained event.
	Analytics(ctx context.Context, r Range, now time.Time) (Analytics, error)
	// Recent returns the newest limit notifications, newest first. Archived and merged
	// ones are included; deleted ones are not.
	Recent(ctx context.Context, limit int) ([]inbox.Item, error)
	// ByIDs returns the notifications among ids, newest first. An unknown, deleted or
	// other tenant's id is left out.
	ByIDs(ctx context.Context, ids []string) ([]inbox.Item, error)
}

// ItemSource gives every visible notification, newest first. *inbox.MemoryStore satisfies it.
type ItemSource interface {
	Items(ctx context.Context) ([]inbox.Item, error)
}

// MemoryStore is the Store without a database. It is also the reference that PostgresStore must match.
type MemoryStore struct {
	src ItemSource
}

// NewMemoryStore builds a MemoryStore over src.
func NewMemoryStore(src ItemSource) *MemoryStore { return &MemoryStore{src: src} }

// Analytics implements Store with Analyze.
func (m *MemoryStore) Analytics(ctx context.Context, r Range, now time.Time) (Analytics, error) {
	if _, ok := specs[r]; !ok {
		return Analytics{}, ErrInvalidRange
	}
	items, err := m.src.Items(ctx)
	if err != nil {
		return Analytics{}, err
	}
	return Analyze(items, now, r), nil
}

// Recent implements Store.
func (m *MemoryStore) Recent(ctx context.Context, limit int) ([]inbox.Item, error) {
	items, err := m.src.Items(ctx)
	if err != nil {
		return nil, err
	}
	if limit < 1 {
		return []inbox.Item{}, nil
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

// ByIDs implements Store.
func (m *MemoryStore) ByIDs(ctx context.Context, ids []string) ([]inbox.Item, error) {
	items, err := m.src.Items(ctx)
	if err != nil {
		return nil, err
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := []inbox.Item{}
	for _, it := range items {
		if want[it.ID] {
			out = append(out, it)
		}
	}
	return out, nil
}
