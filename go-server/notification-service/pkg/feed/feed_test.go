package feed

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pagination"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

var t0 = time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

func save(t *testing.T, repo *event.InMemoryRepository, id, status string, at time.Time) {
	t.Helper()
	err := repo.Save(context.Background(), event.Event{
		ID: id, Source: "taskify", EventType: "task.assigned", AttentionClass: event.AttentionStandard,
		TenantID: "acme", RecipientID: "u1", InApp: true, CreatedAt: at, Title: "T " + id, Body: "B " + id,
		DecisionState: &event.DecisionState{Status: status, Reason: "rule"}, Payload: map[string]any{"taskId": id},
	})
	if err != nil {
		t.Fatal(err)
	}
}

type fakeLinks struct{ links []actions.Link }

func (f fakeLinks) Links(event.Event) []actions.Link { return f.links }

func TestListValidatesTheQuery(t *testing.T) {
	svc := NewService(event.NewInMemoryRepository(), nil)
	good := Query{TenantID: "acme", UserID: "u1"}
	cases := map[string]struct {
		mutate func(*Query)
		is     error
		text   string
	}{
		"default tenant":      {func(q *Query) { q.TenantID = "default" }, tenant.ErrInvalid, ""},
		"default tenant case": {func(q *Query) { q.TenantID = "DeFaUlT" }, tenant.ErrInvalid, ""},
		"bad tenant":          {func(q *Query) { q.TenantID = "a b" }, tenant.ErrInvalid, ""},
		"bad user":            {func(q *Query) { q.UserID = "a/b" }, tenant.ErrInvalid, ""},
		"limit zero":          {func(q *Query) { q.Limit = "0" }, ErrInvalid, "limit must be a whole number from 1 to 100"},
		"limit too big":       {func(q *Query) { q.Limit = "101" }, ErrInvalid, "from 1 to 100"},
		"limit text":          {func(q *Query) { q.Limit = "ten" }, ErrInvalid, "from 1 to 100"},
		"bad cursor":          {func(q *Query) { q.Cursor = "not-a-cursor" }, ErrInvalid, "cursor is not valid; use the nextCursor from a previous page"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			q := good
			c.mutate(&q)
			_, err := svc.List(context.Background(), q)
			if !errors.Is(err, c.is) {
				t.Fatalf("err = %v, want %v", err, c.is)
			}
			if c.text != "" && !strings.Contains(err.Error(), c.text) {
				t.Errorf("message = %q", err)
			}
			if strings.Contains(err.Error(), "not-a-cursor") || strings.Contains(err.Error(), `"ten"`) {
				t.Errorf("the message repeats the refused value: %q", err)
			}
		})
	}
}

func TestListMapsItemsAndPages(t *testing.T) {
	repo := event.NewInMemoryRepository()
	for i := 0; i < 5; i++ {
		save(t, repo, fmt.Sprintf("n-%d", i), event.DecisionSent, t0.Add(time.Duration(i)*time.Minute))
	}
	save(t, repo, "n-held", event.DecisionDigest, t0.Add(10*time.Minute))
	svc := NewService(repo, nil)
	ctx := context.Background()

	page, err := svc.List(ctx, Query{TenantID: "acme", UserID: "u1", Limit: "4"})
	if err != nil || len(page.Items) != 4 || page.NextCursor == "" {
		t.Fatalf("page 1 = %+v, %v", page, err)
	}
	first := page.Items[0]
	if first.ID != "n-held" || first.DecisionStatus != event.DecisionDigest || first.Title != "T n-held" ||
		first.Body != "B n-held" || first.EventType != "task.assigned" || first.AttentionClass != event.AttentionStandard ||
		first.Payload["taskId"] != "n-held" || !first.CreatedAt.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("first = %+v", first)
	}
	if first.Actions == nil || len(first.Actions) != 0 {
		t.Fatalf("actions = %#v, want an empty list", first.Actions)
	}
	page, err = svc.List(ctx, Query{TenantID: "acme", UserID: "u1", Limit: "4", Cursor: page.NextCursor})
	if err != nil || len(page.Items) != 2 || page.NextCursor != "" {
		t.Fatalf("page 2 = %+v, %v", page, err)
	}
	// Exactly one full page: no next cursor.
	page, err = svc.List(ctx, Query{TenantID: "acme", UserID: "u1", Limit: "6"})
	if err != nil || len(page.Items) != 6 || page.NextCursor != "" {
		t.Fatalf("exact page = %d items, cursor %q, %v", len(page.Items), page.NextCursor, err)
	}
	page, err = svc.List(ctx, Query{TenantID: "acme", UserID: "nobody"})
	if err != nil || page.Items == nil || len(page.Items) != 0 || page.NextCursor != "" {
		t.Fatalf("empty = %+v, %v", page, err)
	}
	page, err = svc.List(ctx, Query{TenantID: "acme", UserID: "u1"})
	if err != nil || len(page.Items) != 6 {
		t.Fatalf("default limit = %d, %v", len(page.Items), err)
	}
}

func TestListAddsActionLinks(t *testing.T) {
	repo := event.NewInMemoryRepository()
	save(t, repo, "n-1", event.DecisionSent, t0)
	links := fakeLinks{links: []actions.Link{{Key: "complete", Label: "Mark done", URL: "https://a.test/v1/actions/tok"}}}
	page, err := NewService(repo, links).List(context.Background(), Query{TenantID: "acme", UserID: "u1"})
	if err != nil || len(page.Items[0].Actions) != 1 {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if a := page.Items[0].Actions[0]; a.Key != "complete" || a.Label != "Mark done" || a.URL != "https://a.test/v1/actions/tok" {
		t.Fatalf("action = %+v", a)
	}
}

type failingReader struct{}

func (failingReader) ListFeed(context.Context, string, string, *pagination.Cursor, int) ([]event.Event, error) {
	return nil, errors.New("boom")
}

func TestListWrapsStoreErrors(t *testing.T) {
	_, err := NewService(failingReader{}, nil).List(context.Background(), Query{TenantID: "acme", UserID: "u1"})
	if err == nil || errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestItemWithoutDecisionOrPayload(t *testing.T) {
	it := NewService(failingReader{}, nil).item(event.Event{ID: "x", CreatedAt: t0})
	if it.DecisionStatus != "" || it.Payload == nil || it.Actions == nil {
		t.Fatalf("item = %+v", it)
	}
}
