package inbox

import (
	"context"
	"fmt"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pagination"
)

// Store answers the inbox queries over every retained event of the console
// workspace. Deleted notifications and tenant events are never returned.
type Store interface {
	// Page returns one page of the items that match q, with the exact total and
	// without Counts. A cursor that is not usable answers ErrInvalid.
	Page(ctx context.Context, q Query) (Page, error)
	// Counts returns the numbers on the inbox tabs; now decides which snoozes still run.
	Counts(ctx context.Context, now time.Time) (Counts, error)
	// Find returns one event with its state, or ErrNotFound.
	Find(ctx context.Context, id string) (Record, error)
	// Get returns one notification with its trail and related events, or ErrNotFound.
	Get(ctx context.Context, id string) (Detail, error)
	// MarkAllRead marks every unread, unarchived event read and returns how many.
	MarkAllRead(ctx context.Context, now time.Time) (int, error)
}

// Record is one event joined with what a person did with it. A Store fills the
// fields of Event that the inbox shows or decides on; the payload may be absent.
type Record struct {
	Event event.Event
	State State
}

// itemOf builds the inbox row of a record that repeats later events were merged into.
func itemOf(rec Record, repeats int) Item {
	e, st := rec.Event, rec.State
	updated := e.CreatedAt
	if st.UpdatedAt.After(updated) {
		updated = st.UpdatedAt
	}
	return Item{
		ID: e.ID, Source: e.Source, EventType: e.EventType, Repository: e.Repository,
		AttentionClass: e.AttentionClass, Priority: LevelOf(e, st), Outcome: OutcomeOf(e),
		DecisionState: e.DecisionState, ThreadID: e.ThreadID, MergedInto: e.MergedInto,
		RepeatCount: repeats, CreatedAt: e.CreatedAt, UpdatedAt: updated,
		Read: st.ReadAt != nil, ReadAt: st.ReadAt, ArchivedAt: st.ArchivedAt,
		AcknowledgedAt: st.AcknowledgedAt, ResolvedAt: st.ResolvedAt, SnoozedUntil: st.SnoozedUntil,
		PriorityOverride: st.PriorityOverride,
	}
}

// newestFirst reports whether q keeps the default order, the only one a cursor can page.
func newestFirst(q Query) bool { return q.Sort == "" || q.Sort == SortNewest }

// cursorOf reads the cursor of q; nil means a numbered page.
func cursorOf(q Query) (*pagination.Cursor, error) {
	if q.Cursor == "" {
		return nil, nil
	}
	if !newestFirst(q) {
		return nil, fmt.Errorf("%w: cursor paging needs the newest-first sort", ErrInvalid)
	}
	c, err := pagination.Decode(q.Cursor)
	if err != nil {
		return nil, fmt.Errorf("%w: the cursor is not valid", ErrInvalid)
	}
	return &c, nil
}

// window picks the page to show of total matches: its size, its number (clamped to
// the last page) and how many matches come before it. A cursor page is always the first.
func window(q Query, total int64, after *pagination.Cursor) (size, number int, offset int64) {
	size = q.PageSize
	if size < 1 {
		size = DefaultPageSize
	}
	size = min(size, MaxPageSize)
	if after != nil {
		return size, 1, 0
	}
	number = max(q.Page, 1)
	if pages := (total + int64(size) - 1) / int64(size); pages > 0 && int64(number) > pages {
		number = int(pages)
	}
	return size, number, int64(number-1) * int64(size)
}

// pageOf assembles a page from the items at its offset; more says that older matches follow.
func pageOf(q Query, items []Item, total int64, number, size int, more bool) Page {
	if items == nil {
		items = []Item{}
	}
	page := Page{Items: items, Total: int(total), Page: number, PageSize: size}
	if newestFirst(q) && more && len(items) > 0 {
		last := items[len(items)-1]
		page.NextCursor = pagination.Encode(pagination.Cursor{At: last.CreatedAt, ID: last.ID})
	}
	return page
}

// detailOf assembles the drawer's answer: the reconstructed steps, then the recorded ones.
func detailOf(rec Record, repeats int, recorded []TrailEntry, related []Item) Detail {
	if related == nil {
		related = []Item{}
	}
	return Detail{Item: itemOf(rec, repeats), Trail: append(reconstruct(rec.Event), recorded...), Related: related}
}
