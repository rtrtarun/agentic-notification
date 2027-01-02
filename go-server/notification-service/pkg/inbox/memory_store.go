package inbox

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pagination"
)

// EventSource is what the memory store reads events from.
// *event.InMemoryRepository satisfies it.
type EventSource interface {
	Get(ctx context.Context, id string) (event.Event, error)
	// ListAll returns every event of the console workspace, oldest first.
	ListAll(ctx context.Context) ([]event.Event, error)
}

// MemoryStore answers inbox queries in process, over every event it is given.
// Used without a database; it is also the reference that PostgresStore must match.
type MemoryStore struct {
	events EventSource
	state  Repository
}

// NewMemoryStore builds a MemoryStore over the events and the inbox state.
func NewMemoryStore(events EventSource, state Repository) *MemoryStore {
	return &MemoryStore{events: events, state: state}
}

// join pairs each event with its state, leaves deleted ones out and counts the
// repeats merged into each event (deleted repeats count too).
func join(events []event.Event, states map[string]State) ([]Record, map[string]int) {
	repeats := map[string]int{}
	for _, e := range events {
		if e.MergedInto != "" {
			repeats[e.MergedInto]++
		}
	}
	out := make([]Record, 0, len(events))
	for _, e := range events {
		st, ok := states[e.ID]
		if !ok {
			st = State{EventID: e.ID}
		}
		if st.DeletedAt != nil {
			continue
		}
		out = append(out, Record{Event: e, State: st})
	}
	return out, repeats
}

func (m *MemoryStore) load(ctx context.Context) ([]Record, map[string]int, error) {
	events, err := m.events.ListAll(ctx)
	if err != nil {
		return nil, nil, err
	}
	states, err := m.state.All(ctx)
	if err != nil {
		return nil, nil, err
	}
	records, repeats := join(events, states)
	return records, repeats, nil
}

// Page implements Store.
func (m *MemoryStore) Page(ctx context.Context, q Query) (Page, error) {
	after, err := cursorOf(q)
	if err != nil {
		return Page{}, err
	}
	records, repeats, err := m.load(ctx)
	if err != nil {
		return Page{}, err
	}
	wantMerged := containsOutcome(q.Outcomes, OutcomeMerged)

	var matched []Item
	for _, rec := range records {
		if (rec.State.ArchivedAt != nil) != q.Archived {
			continue
		}
		if rec.Event.MergedInto != "" && !wantMerged {
			continue
		}
		it := itemOf(rec, repeats[rec.Event.ID])
		if !matches(it, q) || (after != nil && !after.Before(it.CreatedAt, it.ID)) {
			continue
		}
		matched = append(matched, it)
	}
	sortItems(matched, q.Sort)

	total := int64(len(matched))
	size, number, offset := window(q, total, after)
	from := min(offset, total)
	to := min(from+int64(size), total)
	return pageOf(q, matched[from:to], total, number, size, to < total), nil
}

// Counts implements Store.
func (m *MemoryStore) Counts(ctx context.Context, now time.Time) (Counts, error) {
	records, _, err := m.load(ctx)
	if err != nil {
		return Counts{}, err
	}
	var c Counts
	for _, rec := range records {
		e, st := rec.Event, rec.State
		if st.ArchivedAt != nil {
			c.Archived++
			continue
		}
		if e.MergedInto != "" {
			continue
		}
		c.All++
		snoozed := st.SnoozedUntil != nil && st.SnoozedUntil.After(now)
		if st.ReadAt == nil && !snoozed {
			c.Unread++
		}
		switch LevelOf(e, st) {
		case LevelCritical:
			c.Critical++
		case LevelHigh:
			c.High++
		case LevelNormal:
			c.Normal++
		default:
			c.Low++
		}
		switch OutcomeOf(e) {
		case OutcomeHeld:
			c.Held++
		case OutcomeDelivered:
			c.Delivered++
		case OutcomeSuppressed:
			c.Suppressed++
		}
	}
	return c, nil
}

// Find implements Store.
func (m *MemoryStore) Find(ctx context.Context, id string) (Record, error) {
	e, err := m.events.Get(ctx, id)
	if errors.Is(err, event.ErrNotFound) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, err
	}
	st, err := m.state.Get(ctx, id)
	if err != nil {
		return Record{}, err
	}
	if st.DeletedAt != nil {
		return Record{}, ErrNotFound
	}
	return Record{Event: e, State: st}, nil
}

// Get implements Store.
func (m *MemoryStore) Get(ctx context.Context, id string) (Detail, error) {
	self, err := m.Find(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	recorded, err := m.state.Trail(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	records, repeats, err := m.load(ctx)
	if err != nil {
		return Detail{}, err
	}
	// Related: same thread, same dedup key, or the same repository, nearest first.
	s := self.Event
	var related []Item
	for _, rec := range records {
		e := rec.Event
		if e.ID == id {
			continue
		}
		sameThread := s.ThreadID != "" && e.ThreadID == s.ThreadID
		sameKey := s.DedupKey != "" && e.DedupKey == s.DedupKey
		sameRepo := s.Repository != "" && e.Repository == s.Repository
		if sameThread || sameKey || sameRepo {
			related = append(related, itemOf(rec, repeats[e.ID]))
		}
	}
	sortItems(related, SortNewest)
	if len(related) > maxRelated {
		related = related[:maxRelated]
	}
	return detailOf(self, repeats[id], recorded, related), nil
}

// MarkAllRead implements Store.
func (m *MemoryStore) MarkAllRead(ctx context.Context, now time.Time) (int, error) {
	records, _, err := m.load(ctx)
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, rec := range records {
		st := rec.State
		if st.ReadAt != nil || st.ArchivedAt != nil {
			continue
		}
		st.ReadAt, st.UpdatedAt = &now, now
		if err := m.state.Save(ctx, st); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

func matches(it Item, q Query) bool {
	if len(q.Priorities) > 0 && !containsLevel(q.Priorities, it.Priority) {
		return false
	}
	if len(q.Outcomes) > 0 && !containsOutcome(q.Outcomes, it.Outcome) {
		return false
	}
	if q.Read != nil && it.Read != *q.Read {
		return false
	}
	if q.Source != "" && !strings.EqualFold(it.Source, q.Source) {
		return false
	}
	if q.Repository != "" && !strings.EqualFold(it.Repository, q.Repository) {
		return false
	}
	if q.From != nil && it.CreatedAt.Before(*q.From) {
		return false
	}
	if q.To != nil && it.CreatedAt.After(*q.To) {
		return false
	}
	terms := strings.Fields(strings.ToLower(q.Text))
	if len(terms) == 0 {
		return true
	}
	text := searchText(it)
	for _, t := range terms {
		if !strings.Contains(text, t) {
			return false
		}
	}
	return true
}

// searchText is what the q filter searches. searchExpr in postgres_store.go builds the same text.
func searchText(it Item) string {
	parts := []string{it.ID, it.Source, strings.ReplaceAll(it.EventType, "_", " "), it.EventType, it.Repository,
		string(it.Priority), string(it.Outcome)}
	if it.DecisionState != nil {
		parts = append(parts, it.DecisionState.Status, it.DecisionState.Reason, it.DecisionState.MatchedRule)
	}
	return strings.ToLower(strings.Join(parts, " "))
}

func containsLevel(ls []Level, l Level) bool {
	for _, x := range ls {
		if x == l {
			return true
		}
	}
	return false
}

func containsOutcome(os []Outcome, o Outcome) bool {
	for _, x := range os {
		if x == o {
			return true
		}
	}
	return false
}

func sortItems(items []Item, order string) {
	newest := func(i, j int) bool {
		return pagination.Newer(items[i].CreatedAt, items[i].ID, items[j].CreatedAt, items[j].ID)
	}
	sort.SliceStable(items, func(i, j int) bool {
		switch order {
		case SortOldest:
			return items[i].CreatedAt.Before(items[j].CreatedAt)
		case SortPriority:
			if ri, rj := levelRank(items[i].Priority), levelRank(items[j].Priority); ri != rj {
				return ri < rj
			}
		case SortLowest:
			if ri, rj := levelRank(items[i].Priority), levelRank(items[j].Priority); ri != rj {
				return ri > rj
			}
		case SortUpdated:
			if !items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
				return items[i].UpdatedAt.After(items[j].UpdatedAt)
			}
		}
		return newest(i, j)
	})
}

// Items returns every visible notification of the workspace, archived and merged ones
// included, newest first. Repeat counts are filled.
func (m *MemoryStore) Items(ctx context.Context) ([]Item, error) {
	records, repeats, err := m.load(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(records))
	for _, rec := range records {
		out = append(out, itemOf(rec, repeats[rec.Event.ID]))
	}
	sortItems(out, SortNewest)
	return out, nil
}
