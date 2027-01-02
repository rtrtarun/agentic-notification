package attention

import (
	"context"
	"sort"
	"sync"
	"time"
)

// ScheduleEntry is the digest schedule of one console person: when the next digest is due.
type ScheduleEntry struct {
	UserID       string
	NextDueAt    time.Time
	LastDigestAt time.Time
	// Attempts counts the failed runs since the last good run.
	Attempts int
}

// ScheduleStore keeps the due times of personal digests (the digest_schedules table). It serves
// the console workspace only: the tenant filter is part of every implementation, and a row of
// another tenant is never read, claimed or changed. Implementations: MemoryScheduleStore and
// PostgresScheduleStore.
type ScheduleStore interface {
	// Put sets the next due time of a person. It creates the row or changes it, and it keeps the
	// lease and the time of the last digest.
	Put(ctx context.Context, userID string, nextDue time.Time) error
	// Delete removes the row of a person. It does nothing when there is no row.
	Delete(ctx context.Context, userID string) error
	// Get returns the row of a person and whether it exists.
	Get(ctx context.Context, userID string) (ScheduleEntry, bool, error)
	// Claim takes at most limit rows that are due at now and have no active lease, oldest due time
	// first, and leases each for the lease time. Two callers never get the same row.
	Claim(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]ScheduleEntry, error)
	// Complete ends a run: it sets the next due time, ends the lease and resets the failed runs.
	// A zero digestAt keeps the time of the last digest.
	Complete(ctx context.Context, userID string, next, digestAt time.Time) error
	// Retry ends a failed run: it counts the failure, ends the lease and sets the time of the next try.
	Retry(ctx context.Context, userID string, at time.Time) error
}

type memoryRow struct {
	entry ScheduleEntry
	lease time.Time
}

// MemoryScheduleStore is the in-process ScheduleStore, used without a database and in tests.
type MemoryScheduleStore struct {
	mu   sync.Mutex
	rows map[string]*memoryRow
}

// NewMemoryScheduleStore returns an empty store.
func NewMemoryScheduleStore() *MemoryScheduleStore {
	return &MemoryScheduleStore{rows: map[string]*memoryRow{}}
}

// Put implements ScheduleStore.
func (m *MemoryScheduleStore) Put(ctx context.Context, userID string, nextDue time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[userID]; ok {
		r.entry.NextDueAt, r.entry.Attempts = nextDue, 0
		return nil
	}
	m.rows[userID] = &memoryRow{entry: ScheduleEntry{UserID: userID, NextDueAt: nextDue}}
	return nil
}

// Delete implements ScheduleStore.
func (m *MemoryScheduleStore) Delete(ctx context.Context, userID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, userID)
	return nil
}

// Get implements ScheduleStore.
func (m *MemoryScheduleStore) Get(ctx context.Context, userID string) (ScheduleEntry, bool, error) {
	if err := ctx.Err(); err != nil {
		return ScheduleEntry{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[userID]
	if !ok {
		return ScheduleEntry{}, false, nil
	}
	return r.entry, true, nil
}

// Claim implements ScheduleStore.
func (m *MemoryScheduleStore) Claim(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]ScheduleEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []*memoryRow
	for _, r := range m.rows {
		if !r.entry.NextDueAt.After(now) && !r.lease.After(now) {
			due = append(due, r)
		}
	}
	sort.Slice(due, func(a, b int) bool { return due[a].entry.NextDueAt.Before(due[b].entry.NextDueAt) })
	if limit > 0 && len(due) > limit {
		due = due[:limit]
	}
	out := make([]ScheduleEntry, 0, len(due))
	for _, r := range due {
		r.lease = now.Add(lease)
		out = append(out, r.entry)
	}
	return out, nil
}

// Complete implements ScheduleStore.
func (m *MemoryScheduleStore) Complete(ctx context.Context, userID string, next, digestAt time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[userID]; ok {
		r.entry.NextDueAt, r.entry.Attempts, r.lease = next, 0, time.Time{}
		if !digestAt.IsZero() {
			r.entry.LastDigestAt = digestAt
		}
	}
	return nil
}

// Retry implements ScheduleStore.
func (m *MemoryScheduleStore) Retry(ctx context.Context, userID string, at time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[userID]; ok {
		r.entry.NextDueAt, r.entry.Attempts, r.lease = at, r.entry.Attempts+1, time.Time{}
	}
	return nil
}

func sortByDue(list []ScheduleEntry) {
	sort.Slice(list, func(a, b int) bool { return list[a].NextDueAt.Before(list[b].NextDueAt) })
}
