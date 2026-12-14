package feed

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pagination"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

const (
	// DefaultLimit is the page size when the caller names none.
	DefaultLimit = 20
	// MaxLimit is the largest page a caller may ask for.
	MaxLimit = 100
)

// ErrInvalid is wrapped by the validation errors of a feed query. Its messages never repeat the
// value that was refused.
var ErrInvalid = errors.New("invalid feed query")

// Reader is the store of in-app items: the person's in-app events of one tenant, newest first,
// strictly older than after when it is set, at most limit of them.
type Reader interface {
	ListFeed(ctx context.Context, tenantID, userID string, after *pagination.Cursor, limit int) ([]event.Event, error)
}

// Linker makes the action links of one notification. It is optional.
type Linker interface {
	Links(evt event.Event) []actions.Link
}

// Query is a feed request as it arrives: Limit and Cursor are the raw query values.
type Query struct {
	TenantID string
	UserID   string
	Limit    string
	Cursor   string
}

// Action is one action link of an item. The URL is a secret for that person only.
type Action struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Item is one entry of the feed. There is no read state: the app keeps its own and sends
// "opened" feedback.
type Item struct {
	ID             string         `json:"id"`
	EventType      string         `json:"eventType"`
	Title          string         `json:"title"`
	Body           string         `json:"body"`
	Payload        map[string]any `json:"payload"`
	AttentionClass string         `json:"attentionClass"`
	DecisionStatus string         `json:"decisionStatus"`
	CreatedAt      time.Time      `json:"createdAt"`
	Actions        []Action       `json:"actions"`
}

// Page is one page of the feed. NextCursor is empty on the last page.
type Page struct {
	Items      []Item `json:"items"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// Service reads a person's in-app feed. It only reads: it never changes a notification's class or
// status, so critical items are shown exactly as they were decided.
type Service struct {
	reader Reader
	links  Linker
}

// NewService returns a Service that reads from reader. links may be nil, and then items carry no
// actions.
func NewService(reader Reader, links Linker) *Service {
	return &Service{reader: reader, links: links}
}

// List validates q and returns one page. One row more than the limit is read so NextCursor is
// only set when another page exists.
func (s *Service) List(ctx context.Context, q Query) (Page, error) {
	if err := tenant.ValidateExternal(q.TenantID); err != nil {
		return Page{}, err
	}
	if err := tenant.ValidateUserID(q.UserID); err != nil {
		return Page{}, err
	}
	limit, err := parseLimit(q.Limit)
	if err != nil {
		return Page{}, err
	}
	var after *pagination.Cursor
	if q.Cursor != "" {
		c, err := pagination.Decode(q.Cursor)
		if err != nil {
			return Page{}, fmt.Errorf("%w: cursor is not valid; use the nextCursor from a previous page", ErrInvalid)
		}
		after = &c
	}
	rows, err := s.reader.ListFeed(ctx, q.TenantID, q.UserID, after, limit+1)
	if err != nil {
		return Page{}, fmt.Errorf("read in-app feed: %w", err)
	}
	page := Page{Items: []Item{}}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.NextCursor = pagination.Encode(pagination.Cursor{At: last.CreatedAt, ID: last.ID})
	}
	for _, e := range rows {
		page.Items = append(page.Items, s.item(e))
	}
	return page, nil
}

func parseLimit(raw string) (int, error) {
	if raw == "" {
		return DefaultLimit, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > MaxLimit {
		return 0, fmt.Errorf("%w: limit must be a whole number from 1 to %d", ErrInvalid, MaxLimit)
	}
	return n, nil
}

func (s *Service) item(e event.Event) Item {
	it := Item{
		ID: e.ID, EventType: e.EventType, Title: e.Title, Body: e.Body, Payload: e.Payload,
		AttentionClass: e.AttentionClass, CreatedAt: e.CreatedAt.UTC(), Actions: []Action{},
	}
	if it.Payload == nil {
		it.Payload = map[string]any{}
	}
	if e.DecisionState != nil {
		it.DecisionStatus = e.DecisionState.Status
	}
	if s.links != nil {
		for _, l := range s.links.Links(e) {
			it.Actions = append(it.Actions, Action{Key: l.Key, Label: l.Label, URL: l.URL})
		}
	}
	return it
}
