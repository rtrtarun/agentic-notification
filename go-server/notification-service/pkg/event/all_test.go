package event

import (
	"context"

	"github.com/agentpulse/notification-service/pkg/pagination"
)

// allEvents returns every event of the console workspace, oldest first, by reading the pages
// of r. Internal tests use it because package eventtest imports this package.
func allEvents(ctx context.Context, r interface {
	Page(ctx context.Context, q PageQuery) ([]Event, bool, error)
}) ([]Event, error) {
	var newest []Event
	var before *pagination.Cursor
	for {
		page, more, err := r.Page(ctx, PageQuery{Before: before, Limit: DefaultListLimit})
		if err != nil {
			return nil, err
		}
		newest = append(newest, page...)
		if !more || len(page) == 0 {
			break
		}
		last := page[len(page)-1]
		before = &pagination.Cursor{At: last.CreatedAt, ID: last.ID}
	}
	for i, j := 0, len(newest)-1; i < j; i, j = i+1, j-1 {
		newest[i], newest[j] = newest[j], newest[i]
	}
	return newest, nil
}
