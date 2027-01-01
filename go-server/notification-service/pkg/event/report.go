package event

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/agentpulse/notification-service/pkg/pagination"
)

// SourceSummary counts every retained event of one source in the console workspace.
type SourceSummary struct {
	// Total is the number of events.
	Total int
	// LastAt is the creation time of the newest event; nil when there is none.
	LastAt *time.Time
	// LastType is the type of the newest event. Of several at that time, the one with the lowest
	// id bytes wins.
	LastType string
	// Top lists the most frequent event types: the highest count first, then the name in byte order.
	Top []TypeCount
}

// HeldCursor is the position after which Held reads, in the order (creation time, id bytes).
// An empty ID means that each event created at At is before the position. At with a non-empty
// ID is always a stored creation time, so it is a whole microsecond.
type HeldCursor struct {
	At time.Time
	ID string
}

// before reports whether the cursor is before an event created at at with this id.
func (c HeldCursor) before(at time.Time, id string) bool {
	return at.After(c.At) || (c.ID != "" && at.Equal(c.At) && id > c.ID)
}

// TypeCount is an event type with the number of its events.
type TypeCount struct {
	EventType string
	Count     int
}

// ReportReader reads what traces, digests and integrations show (milestone 43c). Every method
// reads the console workspace only, and events of any age. Repository embeds it.
type ReportReader interface {
	// RecentTraceIDs returns the ids of at most limit agent runs: the run with the newest step
	// first, and runs with equal newest times in the byte order of their ids. Below 1 it returns none.
	RecentTraceIDs(ctx context.Context, limit int) ([]string, error)
	// TraceSteps returns every event of the given runs, oldest first, ordered by creation time
	// and then by the bytes of the id. An unknown or empty run id matches nothing.
	TraceSteps(ctx context.Context, traceIDs []string) ([]Event, error)
	// Held returns at most limit events that were held back, after the cursor and created at or
	// before to, ordered by creation time and then by the bytes of the id: status digest, delayed
	// or budget_exceeded. It never returns a critical event or a merged repeat. Below 1 it returns none.
	Held(ctx context.Context, after HeldCursor, to time.Time, limit int) ([]Event, error)
	// SourceSummary summarises the events of one source, with at most topN event types.
	SourceSummary(ctx context.Context, source string, topN int) (SourceSummary, error)
}

// RecentTraceIDs implements ReportReader.
func (r *InMemoryRepository) RecentTraceIDs(ctx context.Context, limit int) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit < 1 {
		return nil, nil
	}
	newest := map[string]time.Time{}
	r.mu.Lock()
	for _, e := range r.events {
		if !r.inView(e) || e.TraceID == "" {
			continue
		}
		if at, ok := newest[e.TraceID]; !ok || e.CreatedAt.After(at) {
			newest[e.TraceID] = e.CreatedAt
		}
	}
	r.mu.Unlock()
	ids := make([]string, 0, len(newest))
	for id := range newest {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := newest[ids[i]], newest[ids[j]]
		if !a.Equal(b) {
			return a.After(b)
		}
		return ids[i] < ids[j]
	})
	return ids[:min(limit, len(ids))], nil
}

// TraceSteps implements ReportReader.
func (r *InMemoryRepository) TraceSteps(ctx context.Context, traceIDs []string) ([]Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r.consoleOldestFirst(func(e Event) bool {
		return e.TraceID != "" && slices.Contains(traceIDs, e.TraceID)
	}), nil
}

// Held implements ReportReader.
func (r *InMemoryRepository) Held(ctx context.Context, after HeldCursor, to time.Time, limit int) ([]Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit < 1 {
		return nil, nil
	}
	after.At, to = after.At.Truncate(time.Microsecond), to.Truncate(time.Microsecond)
	out := r.consoleOldestFirst(func(e Event) bool {
		return isHeld(e) && after.before(e.CreatedAt, e.ID) && !e.CreatedAt.After(to)
	})
	return out[:min(limit, len(out))], nil
}

// isHeld reports whether e waits for a digest. A critical event never does.
func isHeld(e Event) bool {
	if e.AttentionClass == AttentionCritical || e.MergedInto != "" || e.DecisionState == nil {
		return false
	}
	switch e.DecisionState.Status {
	case DecisionDigest, DecisionDelayed, DecisionBudgetExceeded:
		return true
	}
	return false
}

// SourceSummary implements ReportReader.
func (r *InMemoryRepository) SourceSummary(ctx context.Context, source string, topN int) (SourceSummary, error) {
	if err := ctx.Err(); err != nil {
		return SourceSummary{}, err
	}
	var out SourceSummary
	counts := map[string]int{}
	for _, e := range r.consoleOldestFirst(func(e Event) bool { return e.Source == source }) {
		out.Total++
		counts[e.EventType]++
		if out.LastAt == nil || e.CreatedAt.After(*out.LastAt) {
			at := e.CreatedAt
			out.LastAt, out.LastType = &at, e.EventType
		}
	}
	for eventType, n := range counts {
		out.Top = append(out.Top, TypeCount{EventType: eventType, Count: n})
	}
	sort.Slice(out.Top, func(i, j int) bool {
		if out.Top[i].Count != out.Top[j].Count {
			return out.Top[i].Count > out.Top[j].Count
		}
		return out.Top[i].EventType < out.Top[j].EventType
	})
	out.Top = out.Top[:max(0, min(topN, len(out.Top)))]
	return out, nil
}

// consoleOldestFirst returns the console workspace's events that keep accepts, ordered by
// creation time and then by the bytes of the id.
func (r *InMemoryRepository) consoleOldestFirst(keep func(Event) bool) []Event {
	r.mu.Lock()
	var out []Event
	for _, e := range r.events {
		if r.inView(e) && keep(e) {
			out = append(out, e)
		}
	}
	r.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		return pagination.Newer(out[j].CreatedAt, out[j].ID, out[i].CreatedAt, out[i].ID)
	})
	return out
}
