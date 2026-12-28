package inbox

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

const (
	maxSnooze    = 30 * 24 * time.Hour
	minSnooze    = time.Minute
	maxRelated   = 10
	maxBulkItems = 100
)

// Service answers inbox queries and applies people's actions. It reads through
// a Store and writes only its own state.
type Service struct {
	events event.Repository
	state  Repository
	store  Store
	now    func() time.Time
}

// NewService builds the inbox service. events serves only Items; every inbox
// read and action goes through store.
func NewService(events event.Repository, state Repository, store Store) *Service {
	return &Service{events: events, state: state, store: store, now: func() time.Time { return time.Now().UTC() }}
}

// WithClock replaces the clock; for tests.
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

// MaxBulk is the most ids one bulk request may carry.
func MaxBulk() int { return maxBulkItems }

// List returns one page of items. Repeats merged into an earlier event are left
// out unless the query asks for the merged outcome; each original carries a repeat count.
func (s *Service) List(ctx context.Context, q Query) (Page, error) {
	page, err := s.store.Page(ctx, q)
	if err != nil {
		return Page{}, err
	}
	if page.Counts, err = s.store.Counts(ctx, s.now()); err != nil {
		return Page{}, err
	}
	return page, nil
}

// Get returns one notification with its trail and related events.
func (s *Service) Get(ctx context.Context, id string) (Detail, error) {
	return s.store.Get(ctx, id)
}

// reconstruct derives the processing steps from what is stored about the event.
// The store keeps one timestamp, so every step carries it and is marked reconstructed.
func reconstruct(e event.Event) []TrailEntry {
	at := e.CreatedAt
	steps := []TrailEntry{
		{Step: "received", Detail: e.Source + " " + e.EventType, At: at, Reconstructed: true},
		{Step: "classified", Detail: e.AttentionClass, At: at, Reconstructed: true},
	}
	rule := "no rule matched"
	if e.DecisionState != nil && e.DecisionState.MatchedRule != "" {
		rule = e.DecisionState.MatchedRule
	}
	steps = append(steps, TrailEntry{Step: "rules", Detail: rule, At: at, Reconstructed: true})
	dedup := "not a repeat"
	if e.MergedInto != "" {
		dedup = "merged into " + e.MergedInto
	}
	steps = append(steps, TrailEntry{Step: "dedup", Detail: dedup, At: at, Reconstructed: true})
	if e.DecisionState != nil {
		steps = append(steps, TrailEntry{Step: "outcome", Detail: e.DecisionState.Status, At: at, Reconstructed: true})
	}
	return steps
}

// Apply performs one action. Every action except read and unread is added to the trail.
func (s *Service) Apply(ctx context.Context, id string, a Action) error {
	rec, err := s.store.Find(ctx, id)
	if err != nil {
		return err
	}
	return s.apply(ctx, rec, a)
}

func (s *Service) apply(ctx context.Context, rec Record, a Action) error {
	now := s.now()
	st := rec.State
	detail := ""
	switch a.Type {
	case ActionRead:
		if st.ReadAt == nil {
			st.ReadAt = &now
		}
	case ActionUnread:
		st.ReadAt = nil
	case ActionArchive:
		st.ArchivedAt = &now
	case ActionUnarchive:
		st.ArchivedAt = nil
	case ActionDelete:
		st.DeletedAt = &now
	case ActionAcknowledge:
		st.AcknowledgedAt = &now
		st.ReadAt = firstTime(st.ReadAt, now)
	case ActionResolve:
		st.ResolvedAt = &now
		st.ReadAt = firstTime(st.ReadAt, now)
	case ActionSnooze:
		d := a.Until.Sub(now)
		if d < minSnooze || d > maxSnooze {
			return fmt.Errorf("%w: snooze must be between 1 minute and 30 days", ErrInvalid)
		}
		until := a.Until.UTC()
		st.SnoozedUntil = &until
		detail = "until " + until.Format(time.RFC3339)
	case ActionUnsnooze:
		st.SnoozedUntil = nil
	case ActionPriority:
		if rec.Event.AttentionClass == event.AttentionCritical {
			return fmt.Errorf("%w: critical events cannot be reprioritised", ErrInvalid)
		}
		if a.Priority != "" && (!ValidLevel(a.Priority) || a.Priority == LevelCritical) {
			return fmt.Errorf("%w: priority must be high, normal or low", ErrInvalid)
		}
		st.PriorityOverride = a.Priority
		detail = string(a.Priority)
		if detail == "" {
			detail = "cleared"
		}
	default:
		return fmt.Errorf("%w: unknown action %q", ErrInvalid, a.Type)
	}
	st.UpdatedAt = now
	if err := s.state.Save(ctx, st); err != nil {
		return err
	}
	if a.Type == ActionRead || a.Type == ActionUnread {
		return nil
	}
	return s.state.AppendTrail(ctx, rec.Event.ID, TrailEntry{Step: string(a.Type), Detail: detail, At: now})
}

func firstTime(existing *time.Time, now time.Time) *time.Time {
	if existing != nil {
		return existing
	}
	return &now
}

// publicError keeps storage error text out of responses.
func publicError(err error) string {
	if errors.Is(err, ErrInvalid) || errors.Is(err, ErrNotFound) {
		return err.Error()
	}
	return "could not apply the action"
}

// MarkAllRead marks every visible, unarchived event read and returns how many changed.
func (s *Service) MarkAllRead(ctx context.Context) (int, error) {
	return s.store.MarkAllRead(ctx, s.now())
}

// Bulk applies one action to many ids. A failure on one id does not stop the others.
// Every id is looked up before the first write, so a failed read changes nothing.
func (s *Service) Bulk(ctx context.Context, ids []string, a Action) ([]BulkResult, error) {
	if len(ids) == 0 || len(ids) > maxBulkItems {
		return nil, fmt.Errorf("%w: ids must hold 1 to %d entries", ErrInvalid, maxBulkItems)
	}
	found := make(map[string]Record, len(ids))
	for _, id := range ids {
		rec, err := s.store.Find(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		found[id] = rec
	}
	results := make([]BulkResult, 0, len(ids))
	for _, id := range ids {
		rec, ok := found[id]
		if !ok {
			results = append(results, BulkResult{ID: id, Error: ErrNotFound.Error()})
			continue
		}
		if err := s.apply(ctx, rec, a); err != nil {
			results = append(results, BulkResult{ID: id, Error: publicError(err)})
			continue
		}
		results = append(results, BulkResult{ID: id, OK: true})
	}
	return results, nil
}

// Items returns the visible notifications among the newest event.DefaultListLimit
// events, archived ones included, newest first, for analytics and activity.
// Hidden (deleted) notifications are left out.
func (s *Service) Items(ctx context.Context) ([]Item, error) {
	events, err := s.events.List(ctx)
	if err != nil {
		return nil, err
	}
	states, err := s.state.All(ctx)
	if err != nil {
		return nil, err
	}
	records, repeats := join(events, states)
	items := make([]Item, 0, len(records))
	for _, rec := range records {
		items = append(items, itemOf(rec, repeats[rec.Event.ID]))
	}
	sortItems(items, SortNewest)
	return items, nil
}

// RecentActions returns the newest user actions across all notifications.
func (s *Service) RecentActions(ctx context.Context, limit int) ([]TrailRow, error) {
	return s.state.RecentTrail(ctx, limit)
}
