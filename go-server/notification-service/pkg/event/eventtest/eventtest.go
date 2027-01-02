// Package eventtest holds a helper for tests that need every stored event of the console workspace.
package eventtest

import (
	"context"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pagination"
)

// Pager is the read that All needs. Every event.Repository satisfies it.
type Pager interface {
	Page(ctx context.Context, q event.PageQuery) ([]event.Event, bool, error)
}

// All returns every event of the console workspace, oldest first, in the order of creation time
// and then the bytes of the id. It reads the pages of repo, so it works on every implementation.
// Use it in tests only: the service never reads the whole table.
func All(ctx context.Context, repo Pager) ([]event.Event, error) {
	var newest []event.Event
	var before *pagination.Cursor
	for {
		page, more, err := repo.Page(ctx, event.PageQuery{Before: before, Limit: event.DefaultListLimit})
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
