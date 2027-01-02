package attention

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/schedule"
)

// ErrDigestNotFound is returned for an unknown digest id.
var ErrDigestNotFound = errors.New("digest not found")

// ErrDigestInProgress tells the caller that a different caller holds the workspace digest lease.
var ErrDigestInProgress = errors.New("a digest is being made; try again in a minute")

const (
	// maxDigestEvents bounds one digest; the rest wait for the next.
	maxDigestEvents = 500
	// digestLease is longer than the time for one digest. It also limits the time of the run.
	digestLease   = 5 * time.Minute
	maxHighlights = 3
	// maxMessageChars keeps the delivered text readable in an email or a chat message.
	maxMessageChars = 1800
)

// Digest is a summary of what was held back, with the events it covers.
type Digest struct {
	ID   string    `json:"id"`
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// ToID is the id of the last event that a full digest read. The next digest starts after
	// (To, ToID). It is empty when the digest covers each event up to To.
	ToID       string        `json:"toId,omitempty"`
	Count      int           `json:"count"`
	Title      string        `json:"title"`
	Summary    string        `json:"summary"`
	Groups     []DigestGroup `json:"groups"`
	Highlights []Highlight   `json:"highlights"`
	// Model names what wrote it ("heuristic-v1"), for the audit trail.
	Model string `json:"model"`
	// UserID is set on a digest made for one person; it is empty for the workspace digest.
	UserID string `json:"userId,omitempty"`
	// Source is "heuristic" or "model", so a screen can say who wrote it without parsing Model.
	Source    string    `json:"source"`
	CreatedBy string    `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
}

// DigestGroup is the part of a digest about one source or repository.
type DigestGroup struct {
	Key      string   `json:"key"`
	Title    string   `json:"title"`
	Summary  string   `json:"summary"`
	Count    int      `json:"count"`
	EventIDs []string `json:"eventIds"`
}

// Highlight is an event worth looking at first.
type Highlight struct {
	EventID string `json:"eventId"`
	Title   string `json:"title"`
	Reason  string `json:"reason"`
	Score   int    `json:"score"`
}

// DigestStore keeps digests. Implementations: MemoryDigestStore and PostgresDigestStore.
type DigestStore interface {
	Add(ctx context.Context, d Digest) error
	// List returns digests newest first.
	List(ctx context.Context, limit int) ([]Digest, error)
	// ListFor returns one person's digests newest first. List never includes them.
	ListFor(ctx context.Context, userID string, limit int) ([]Digest, error)
	Get(ctx context.Context, id string) (Digest, error)
}

// Events is the part of the event store a digest reads. event.Repository satisfies it.
type Events interface {
	// Held returns the console workspace's held events after the cursor and created at or before
	// to, in the order (creation time, id bytes).
	Held(ctx context.Context, after event.HeldCursor, to time.Time, limit int) ([]event.Event, error)
}

// Notifier hands a finished digest to delivery. It may be nil.
type Notifier interface {
	Notify(ctx context.Context, digestID, title, body string) error
}

// DigestRecorder is told about every stored digest, for metrics. It must not block or do I/O.
type DigestRecorder interface {
	DigestStored(events int)
}

// Generator writes digests from the events that were held back.
type Generator struct {
	events     Events
	store      DigestStore
	classifier Classifier
	summarizer Summarizer
	notifier   Notifier
	recorder   DigestRecorder
	now        func() time.Time
	logger     *slog.Logger
	leases     schedule.Store
	mu         sync.Mutex // one digest at a time, so two triggers cannot cover the same events
}

// NewGenerator builds a generator. The classifier is used to pick highlights and
// may be nil; the notifier may be nil, in which case digests are only stored.
func NewGenerator(events Events, store DigestStore, c Classifier, s Summarizer, n Notifier, logger *slog.Logger) *Generator {
	if logger == nil {
		logger = slog.Default()
	}
	return &Generator{events: events, store: store, classifier: Guarded(c), summarizer: s, notifier: n, now: time.Now, logger: logger, leases: schedule.NewMemoryStore()}
}

// WithRecorder counts stored digests. A nil recorder counts nothing.
func (g *Generator) WithRecorder(r DigestRecorder) *Generator {
	g.recorder = r
	return g
}

// WithLeases shares the workspace digest lease with other replicas. Then only one replica makes each
// digest. Without this call, the lease applies only to this process.
func (g *Generator) WithLeases(leases schedule.Store) *Generator {
	g.leases = leases
	return g
}

// WithClock replaces the clock; for tests.
func (g *Generator) WithClock(now func() time.Time) *Generator {
	g.now = now
	return g
}

// Generate covers everything held back since the previous digest: events whose
// outcome is digest, delayed or budget_exceeded, never critical ones and never merged repeats. It
// returns false and stores nothing when there is nothing to report. A failure to
// hand the digest to delivery is logged; the digest is already stored and can be read.
// It returns ErrDigestInProgress if this replica or a different replica makes a workspace digest.
func (g *Generator) Generate(ctx context.Context, actor string) (Digest, bool, error) {
	d, made, taken, err := g.leased(ctx, actor, 0)
	if err == nil && !taken {
		err = ErrDigestInProgress
	}
	return d, made, err
}

// leased makes the workspace digest with its lease. taken is false if a caller holds the lease, or if
// the last run started less than minGap ago. Then leased makes nothing.
func (g *Generator) leased(ctx context.Context, actor string, minGap time.Duration) (d Digest, made, taken bool, err error) {
	release, taken, err := schedule.Take(ctx, g.leases, schedule.DigestWorkspace, digestLease, minGap)
	if err != nil {
		return Digest{}, false, false, fmt.Errorf("take the digest lease: %w", err)
	}
	if !taken {
		return Digest{}, false, false, nil
	}
	defer func() {
		if err := release(); err != nil {
			g.logger.Warn("releasing the digest lease failed; it ends by itself", "error", err)
		}
	}()
	// The run has the same time limit as the lease. The limit starts after the acquire. Thus the run
	// can stop a short time after the lease ends.
	runCtx, cancel := context.WithTimeout(ctx, digestLease)
	defer cancel()
	d, made, err = g.generate(runCtx, actor, "", nil)
	return d, made, true, err
}

// GenerateFor makes a digest for one person: the same held events, minus the ones
// exclude says that person does not want (their mutes and "never notify" choices).
// It covers what was held since that person's previous digest, is stored and readable,
// and is never delivered: personal delivery needs a per-person target. A critical
// event is never held, so exclude cannot hide one.
func (g *Generator) GenerateFor(ctx context.Context, actor, userID string, exclude func(event.Event) bool) (Digest, bool, error) {
	if userID == "" {
		return Digest{}, false, errors.New("a personal digest needs a person")
	}
	return g.generate(ctx, actor, userID, exclude)
}

func (g *Generator) generate(ctx context.Context, actor, userID string, exclude func(event.Event) bool) (Digest, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	var latest []Digest
	var err error
	if userID == "" {
		latest, err = g.store.List(ctx, 1)
	} else {
		latest, err = g.store.ListFor(ctx, userID, 1)
	}
	if err != nil {
		return Digest{}, false, fmt.Errorf("read previous digest: %w", err)
	}
	after := event.HeldCursor{}
	if len(latest) > 0 {
		after = event.HeldCursor{At: latest[0].To, ID: latest[0].ToID}
	}
	// Stored times have microseconds, so the end of the window does too.
	to := g.now().UTC().Truncate(time.Microsecond)

	held, end, err := g.held(ctx, after, to, exclude)
	if err != nil {
		return Digest{}, false, fmt.Errorf("read events: %w", err)
	}
	if len(held) == 0 {
		return Digest{}, false, nil
	}

	sum, err := g.summarizer.Summarize(ctx, held)
	if err != nil {
		return Digest{}, false, fmt.Errorf("summarise: %w", err)
	}
	model := sum.Model
	if model == "" {
		model = ModelHeuristic
	}
	d := Digest{
		ID: newID(), From: after.At, To: end.At, ToID: end.ID, Count: len(held), Title: sum.Title, Summary: sum.Text,
		Highlights: g.highlights(ctx, held), Model: model, Source: SourceOf(model), UserID: userID, CreatedBy: actor, CreatedAt: g.now().UTC(),
	}
	for _, grp := range sum.Groups {
		d.Groups = append(d.Groups, DigestGroup(grp))
	}
	if err := g.store.Add(ctx, d); err != nil {
		return Digest{}, false, fmt.Errorf("store digest: %w", err)
	}
	if g.recorder != nil {
		g.recorder.DigestStored(d.Count)
	}
	if g.notifier != nil && userID == "" {
		if err := g.notifier.Notify(ctx, d.ID, "Attention digest: "+d.Title, Message(d)); err != nil {
			g.logger.Warn("digest stored but could not be queued for delivery", "digest", d.ID, "error", err)
		}
	}
	return d, true, nil
}

// held returns the events of the next digest and the cursor at the end of the window they cover. It
// reads at most maxDigestEvents at a time. A full read ends at the last event read, also inside one
// creation time, so the next digest starts with the event after it. When exclude removes all of a
// full read, it reads on, so a person's choices cannot stop their digests at the same events each time.
func (g *Generator) held(ctx context.Context, after event.HeldCursor, to time.Time, exclude func(event.Event) bool) ([]event.Event, event.HeldCursor, error) {
	for {
		batch, err := g.events.Held(ctx, after, to, maxDigestEvents+1)
		if err != nil {
			return nil, event.HeldCursor{}, err
		}
		more := len(batch) > maxDigestEvents
		if more {
			batch = batch[:maxDigestEvents]
		}
		var held []event.Event
		for _, e := range batch {
			// The store leaves critical and merged events out. They are refused here again.
			if e.AttentionClass == event.AttentionCritical || e.MergedInto != "" || (exclude != nil && exclude(e)) {
				continue
			}
			held = append(held, e)
		}
		if !more {
			return held, event.HeldCursor{At: to}, nil
		}
		// Keep the oldest and move the window up to the last one read, so the rest go in the next digest.
		last := batch[len(batch)-1]
		next := event.HeldCursor{At: last.CreatedAt, ID: last.ID}
		if len(held) > 0 {
			return held, next, nil
		}
		after = next
	}
}

// highlights picks the held events the classifier scores highest, so the digest
// leads with what is most likely to matter.
func (g *Generator) highlights(ctx context.Context, held []event.Event) []Highlight {
	if g.classifier == nil {
		return nil
	}
	var out []Highlight
	for _, e := range held {
		c, err := g.classifier.Classify(ctx, e)
		if err != nil || c.Score < baseScore { // only events at or above a neutral score are worth leading with
			continue
		}
		out = append(out, Highlight{EventID: e.ID, Title: eventTitle(e), Reason: c.Reason(), Score: c.Score})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Score > out[b].Score })
	if len(out) > maxHighlights {
		out = out[:maxHighlights]
	}
	return out
}

func eventTitle(e event.Event) string {
	title := e.Source + " " + e.EventType
	if e.Repository != "" {
		title += " in " + e.Repository
	}
	return title
}

// Message renders a digest as plain text for email, chat or a text message.
func Message(d Digest) string {
	var b strings.Builder
	b.WriteString(d.Summary)
	if len(d.Highlights) > 0 {
		b.WriteString("\n\nLook at first:")
		for _, h := range d.Highlights {
			fmt.Fprintf(&b, "\n- %s (%s)", h.Title, h.Reason)
		}
	}
	if len(d.Groups) > 0 {
		b.WriteString("\n\nBy place:")
		for _, g := range d.Groups {
			fmt.Fprintf(&b, "\n- %s: %s", g.Title, g.Summary)
		}
	}
	if r := []rune(b.String()); len(r) > maxMessageChars {
		return string(r[:maxMessageChars-1]) + "…"
	}
	return b.String()
}

// Scheduler generates a digest on a fixed interval. With a zero interval it never runs.
type Scheduler struct {
	gen    *Generator
	every  time.Duration
	logger *slog.Logger
}

// NewScheduler builds a scheduler.
func NewScheduler(g *Generator, every time.Duration, logger *slog.Logger) *Scheduler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Scheduler{gen: g, every: every, logger: logger}
}

// Run makes a digest in each interval until ctx stops. All replicas that share the lease make only
// one digest in each interval.
func (s *Scheduler) Run(ctx context.Context) {
	if s.every <= 0 {
		return
	}
	t := time.NewTicker(schedule.PollEvery(s.every))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if d, made, _, err := s.gen.leased(ctx, "schedule", s.every); err != nil {
				s.logger.Error("scheduled digest failed", "error", err)
			} else if made {
				s.logger.Info("digest generated", "digest", d.ID, "events", d.Count)
			}
		}
	}
}

func newID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// MemoryDigestStore is the in-process DigestStore used without a database and in tests.
type MemoryDigestStore struct {
	mu   sync.Mutex
	list []Digest
}

// NewMemoryDigestStore returns an empty store.
func NewMemoryDigestStore() *MemoryDigestStore { return &MemoryDigestStore{} }

// Add implements DigestStore.
func (m *MemoryDigestStore) Add(_ context.Context, d Digest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.list = append(m.list, d)
	return nil
}

// List implements DigestStore: workspace digests only, newest first.
func (m *MemoryDigestStore) List(_ context.Context, limit int) ([]Digest, error) {
	return m.newest("", limit), nil
}

// ListFor implements DigestStore.
func (m *MemoryDigestStore) ListFor(_ context.Context, userID string, limit int) ([]Digest, error) {
	if userID == "" {
		return nil, errors.New("a person is required")
	}
	return m.newest(userID, limit), nil
}

// newest lists digests by creation time, newest first. Digests with the same time go by id in
// byte order, largest first, as the PostgreSQL store does.
func (m *MemoryDigestStore) newest(userID string, limit int) []Digest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Digest, 0, len(m.list))
	for _, d := range m.list {
		if d.UserID == userID {
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if !out[a].CreatedAt.Equal(out[b].CreatedAt) {
			return out[a].CreatedAt.After(out[b].CreatedAt)
		}
		return out[a].ID > out[b].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Get implements DigestStore.
func (m *MemoryDigestStore) Get(_ context.Context, id string) (Digest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.list {
		if d.ID == id {
			return d, nil
		}
	}
	return Digest{}, ErrDigestNotFound
}
