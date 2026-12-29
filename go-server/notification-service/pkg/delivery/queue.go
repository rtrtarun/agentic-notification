package delivery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"sync"
	"time"
)

// Channel IDs used by routing, the queue and the console.
const (
	ChannelEmail = "email"
	ChannelSlack = "slack"
	ChannelTeams = "teams"
	ChannelSMS   = "sms"
	// ChannelCallback marks a job that calls an app back (milestone 40b). It is not a routing
	// channel: ParseChannels refuses it, and only the callback sender handles it.
	ChannelCallback = "callback"
)

// Status is where a job is in its life.
type Status string

const (
	// StatusPending waits for its time; a job that failed once and will retry is pending too.
	StatusPending Status = "pending"
	// StatusSending is leased to a worker. A lease that expires makes the job claimable again.
	StatusSending Status = "sending"
	StatusSent    Status = "sent"
	// StatusDead has used all attempts or can never succeed. A person can retry it.
	StatusDead Status = "dead"
)

// Errors the HTTP layer maps to status codes.
var (
	ErrNotFound     = errors.New("delivery not found")
	ErrNotRetryable = errors.New("only a dead delivery can be retried")
)

// Job is one delivery of one event through one channel. It holds the text but
// never the target: addresses and webhook URLs are resolved from configuration
// when the job is sent, so secrets never reach the database or the console.
type Job struct {
	ID            string    `json:"id"`
	EventID       string    `json:"eventId"`
	Channel       string    `json:"channel"`
	Class         string    `json:"class"`
	Title         string    `json:"title"`
	Message       string    `json:"-"`
	Group         string    `json:"group,omitempty"`
	Status        Status    `json:"status"`
	Attempts      int       `json:"attempts"`
	NextAttemptAt time.Time `json:"nextAttemptAt"`
	LeaseUntil    time.Time `json:"-"`
	LastError     string    `json:"lastError,omitempty"`
	// Direct marks a delivery made inline (critical events) and only logged here.
	Direct    bool      `json:"direct,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// TenantID is the app workspace of a tenant job; empty means the default workspace.
	// RecipientID is the person a tenant job is for. Neither is part of the console API, and
	// the person's address is never stored: it is read when the job is sent.
	TenantID    string `json:"-"`
	RecipientID string `json:"-"`
}

// DefaultTenant is the tenant id of the console workspace; an empty Job.TenantID means it.
const DefaultTenant = "default"

// IsDefaultTenant reports whether the job belongs to the console workspace.
func (j Job) IsDefaultTenant() bool { return j.TenantID == "" || j.TenantID == DefaultTenant }

// IsPersonal tells if the job is for one person. The dispatcher reads the address of that person
// at the time of sending. Each tenant job is personal. A console job is personal if it names a
// recipient.
func (j Job) IsPersonal() bool { return !j.IsDefaultTenant() || j.RecipientID != "" }

// Store keeps the delivery queue. Implementations: MemoryStore and PostgresStore.
type Store interface {
	// Enqueue adds a pending job. It reports false, and changes nothing, when a
	// job for the same event and channel exists, so a redelivered webhook or a
	// retry never sends twice.
	Enqueue(ctx context.Context, j Job) (bool, error)
	// Record stores or replaces the log entry of an inline delivery.
	Record(ctx context.Context, j Job) error
	// Claim leases up to limit jobs that are due and counts the attempt.
	// Claim never returns a tenant job.
	Claim(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]Job, error)
	// ClaimTenant leases due jobs of every tenant other than the default one, the same way.
	ClaimTenant(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]Job, error)
	Complete(ctx context.Context, id string, now time.Time) error
	// Fail records an error. A nil retryAt moves the job to dead.
	Fail(ctx context.Context, id, errText string, retryAt *time.Time, now time.Time) error
	// Requeue moves a dead job back to pending, due now, with its attempts reset.
	Requeue(ctx context.Context, id string, now time.Time) error
	// List returns the newest jobs first.
	List(ctx context.Context, limit int) ([]Job, error)
	Counts(ctx context.Context) (map[Status]int, error)
	// Depth counts the pending, sending and dead jobs of every tenant, for the queue gauge:
	// it describes the deployment, carries no tenant and is never shown to a person.
	Depth(ctx context.Context) (map[Status]int, error)
	// CountSent counts jobs of every tenant sent through channel since the given time: the
	// daily cap it serves limits what the deployment spends.
	CountSent(ctx context.Context, channel string, since time.Time) (int, error)
}

// NewJobID returns a random identifier.
func NewJobID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// MemoryStore is the in-process Store used without a database and in tests.
type MemoryStore struct {
	mu   sync.Mutex
	jobs map[string]*Job
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore { return &MemoryStore{jobs: map[string]*Job{}} }

func (m *MemoryStore) find(eventID, channel string) *Job {
	for _, j := range m.jobs {
		if j.EventID == eventID && j.Channel == channel {
			return j
		}
	}
	return nil
}

// Enqueue implements Store.
func (m *MemoryStore) Enqueue(_ context.Context, j Job) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.find(j.EventID, j.Channel) != nil {
		return false, nil
	}
	cp := j
	m.jobs[j.ID] = &cp
	return true, nil
}

// Record implements Store.
func (m *MemoryStore) Record(_ context.Context, j Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old := m.find(j.EventID, j.Channel); old != nil {
		delete(m.jobs, old.ID)
		j.CreatedAt = old.CreatedAt
	}
	cp := j
	m.jobs[j.ID] = &cp
	return nil
}

// Claim implements Store.
func (m *MemoryStore) Claim(_ context.Context, now time.Time, lease time.Duration, limit int) ([]Job, error) {
	return m.claim(now, lease, limit, true)
}

// ClaimTenant implements Store.
func (m *MemoryStore) ClaimTenant(_ context.Context, now time.Time, lease time.Duration, limit int) ([]Job, error) {
	return m.claim(now, lease, limit, false)
}

func (m *MemoryStore) claim(now time.Time, lease time.Duration, limit int, defaultTenant bool) ([]Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []*Job
	for _, j := range m.jobs {
		if j.IsDefaultTenant() != defaultTenant {
			continue
		}
		pending := j.Status == StatusPending && !j.NextAttemptAt.After(now)
		expired := j.Status == StatusSending && !j.LeaseUntil.After(now)
		if pending || expired {
			due = append(due, j)
		}
	}
	// Ties are broken by ID so the order never depends on map iteration.
	sort.Slice(due, func(a, b int) bool {
		if !due[a].NextAttemptAt.Equal(due[b].NextAttemptAt) {
			return due[a].NextAttemptAt.Before(due[b].NextAttemptAt)
		}
		return due[a].ID < due[b].ID
	})
	if len(due) > limit {
		due = due[:limit]
	}
	out := make([]Job, 0, len(due))
	for _, j := range due {
		j.Status, j.Attempts, j.LeaseUntil, j.UpdatedAt = StatusSending, j.Attempts+1, now.Add(lease), now
		out = append(out, *j)
	}
	return out, nil
}

// Complete implements Store.
func (m *MemoryStore) Complete(_ context.Context, id string, now time.Time) error {
	return m.update(id, func(j *Job) {
		j.Status, j.LastError, j.UpdatedAt = StatusSent, "", now
	})
}

// Fail implements Store.
func (m *MemoryStore) Fail(_ context.Context, id, errText string, retryAt *time.Time, now time.Time) error {
	return m.update(id, func(j *Job) {
		j.LastError, j.UpdatedAt = errText, now
		if retryAt == nil {
			j.Status = StatusDead
			return
		}
		j.Status, j.NextAttemptAt = StatusPending, *retryAt
	})
}

// Requeue implements Store.
func (m *MemoryStore) Requeue(_ context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok || !j.IsDefaultTenant() {
		return ErrNotFound
	}
	if j.Status != StatusDead {
		return ErrNotRetryable
	}
	j.Status, j.Attempts, j.NextAttemptAt, j.UpdatedAt = StatusPending, 0, now, now
	return nil
}

func (m *MemoryStore) update(id string, fn func(*Job)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return ErrNotFound
	}
	fn(j)
	return nil
}

// List implements Store.
func (m *MemoryStore) List(_ context.Context, limit int) ([]Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		if j.IsDefaultTenant() {
			out = append(out, *j)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].CreatedAt.After(out[b].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Counts implements Store.
func (m *MemoryStore) Counts(_ context.Context) (map[Status]int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[Status]int{}
	for _, j := range m.jobs {
		if j.IsDefaultTenant() {
			out[j.Status]++
		}
	}
	return out, nil
}

// Depth implements Store. It deliberately counts every tenant.
func (m *MemoryStore) Depth(_ context.Context) (map[Status]int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[Status]int{}
	for _, j := range m.jobs {
		if j.Status == StatusPending || j.Status == StatusSending || j.Status == StatusDead {
			out[j.Status]++
		}
	}
	return out, nil
}

// CountSent implements Store.
func (m *MemoryStore) CountSent(_ context.Context, channel string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, j := range m.jobs {
		if j.Channel == channel && j.Status == StatusSent && !j.UpdatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}
