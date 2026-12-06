package event

import (
	"context"
	"fmt"
	"sort"

	"github.com/agentpulse/notification-service/pkg/pagination"
)

// ListFeed returns up to limit of the person's in-app events, newest first (created_at, then id),
// strictly older than after when it is set. Merged duplicates are left out; held, muted and
// delayed events are kept so the app can show them with their status. The tenant and the person
// are both part of the filter, and the default workspace never matches.
func (r *InMemoryRepository) ListFeed(ctx context.Context, tenantID, userID string, after *pagination.Cursor, limit int) ([]Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Event
	for _, e := range r.events {
		if !ownedBy(e, tenantID, userID) || !e.InApp || isMergedDuplicate(e) {
			continue
		}
		if after != nil && !after.Before(e.CreatedAt, e.ID) {
			continue
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return pagination.Newer(out[i].CreatedAt, out[i].ID, out[j].CreatedAt, out[j].ID)
	})
	if limit >= 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// isMergedDuplicate reports whether dedup folded e into an earlier event.
func isMergedDuplicate(e Event) bool {
	return e.MergedInto != "" || (e.DecisionState != nil && e.DecisionState.Status == DecisionMerged)
}

// ListFeed implements the feed read described on InMemoryRepository.ListFeed. The query names
// in_app so it is served by events_in_app_feed_idx (tenant_id, recipient_id, created_at DESC,
// id DESC). Counts are bound as int64.
func (r *PostgresRepository) ListFeed(ctx context.Context, tenantID, userID string, after *pagination.Cursor, limit int) ([]Event, error) {
	query := `SELECT ` + eventColumns + `, title, body FROM events
		WHERE tenant_id = $1 AND recipient_id = $2 AND tenant_id <> 'default' AND in_app
		  AND merged_into IS NULL AND decision_status IS DISTINCT FROM 'merged'`
	args := []any{tenantID, userID}
	if after != nil {
		query += ` AND (created_at, id) < ($3, $4)`
		args = append(args, after.At, after.ID)
	}
	args = append(args, int64(limit))
	query += fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT $%d`, len(args))
	rows, err := r.queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list in-app feed: %w", err)
	}
	list, err := scanEventsWith(rows, func(e *Event) []any { return []any{&e.Title, &e.Body} })
	if err != nil {
		return nil, fmt.Errorf("read in-app feed: %w", err)
	}
	for i := range list {
		list[i].TenantID, list[i].RecipientID, list[i].InApp = tenantID, userID, true
	}
	return list, nil
}
