package event

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// payloadTaskID is the payload key the app's task id travels under; see LatestForTask.
const payloadTaskID = "taskId"

// GetForRecipient returns the event with this id when it belongs to this tenant and this
// recipient. An unknown id, another tenant's event and another person's event all answer
// ok = false, so a caller cannot tell them apart.
func (r *InMemoryRepository) GetForRecipient(ctx context.Context, tenantID, userID, id string) (Event, bool, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events {
		if e.ID == id && ownedBy(e, tenantID, userID) {
			return e, true, nil
		}
	}
	return Event{}, false, nil
}

// LatestForTask returns the recipient's newest event in the tenant whose payload.taskId is
// exactly this JSON string (a number never matches). Ties in time go to the higher id.
func (r *InMemoryRepository) LatestForTask(ctx context.Context, tenantID, userID, taskID string) (Event, bool, error) {
	if err := ctx.Err(); err != nil {
		return Event{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var best Event
	found := false
	for _, e := range r.events {
		if !ownedBy(e, tenantID, userID) {
			continue
		}
		if got, ok := e.Payload[payloadTaskID].(string); !ok || got != taskID {
			continue
		}
		if !found || e.CreatedAt.After(best.CreatedAt) || (e.CreatedAt.Equal(best.CreatedAt) && e.ID > best.ID) {
			best, found = e, true
		}
	}
	return best, found, nil
}

// ownedBy reports whether e is a tenant event of this tenant addressed to this person. The
// default workspace never matches: it has no recipients.
func ownedBy(e Event, tenantID, userID string) bool {
	return !e.IsDefaultTenant() && e.TenantID == tenantID && e.RecipientID == userID && userID != ""
}

// GetForRecipient implements the lookup described on InMemoryRepository.GetForRecipient.
func (r *PostgresRepository) GetForRecipient(ctx context.Context, tenantID, userID, id string) (Event, bool, error) {
	rows, err := r.queryer.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM events WHERE tenant_id = $1 AND recipient_id = $2 AND id = $3 AND tenant_id <> 'default'`,
		tenantID, userID, id)
	if err != nil {
		return Event{}, false, fmt.Errorf("get event for recipient: %w", err)
	}
	evt, ok, err := firstEvent(rows)
	if err != nil || !ok {
		return evt, ok, err
	}
	return r.withTenantFields(ctx, evt, tenantID, userID)
}

// withTenantFields adds what eventColumns leaves out and a tenant event needs: its owner, its
// recipient and its human text (the action page shows the title).
func (r *PostgresRepository) withTenantFields(ctx context.Context, evt Event, tenantID, userID string) (Event, bool, error) {
	rows, err := r.queryer.QueryContext(ctx, `SELECT title, body FROM events WHERE id = $1 AND tenant_id = $2`, evt.ID, tenantID)
	if err != nil {
		return Event{}, false, fmt.Errorf("get event text: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return Event{}, false, rows.Err()
	}
	if err := rows.Scan(&evt.Title, &evt.Body); err != nil {
		return Event{}, false, fmt.Errorf("scan event text: %w", err)
	}
	evt.TenantID, evt.RecipientID = tenantID, userID
	return evt, true, rows.Err()
}

// LatestForTask implements the lookup described on InMemoryRepository.LatestForTask. The
// jsonb_typeof guard keeps a numeric taskId from matching its text form.
func (r *PostgresRepository) LatestForTask(ctx context.Context, tenantID, userID, taskID string) (Event, bool, error) {
	rows, err := r.queryer.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM events
		 WHERE tenant_id = $1 AND recipient_id = $2 AND tenant_id <> 'default'
		   AND jsonb_typeof(payload->'taskId') = 'string' AND payload->>'taskId' = $3
		 ORDER BY created_at DESC, id DESC LIMIT 1`,
		tenantID, userID, taskID)
	if err != nil {
		return Event{}, false, fmt.Errorf("latest event for task: %w", err)
	}
	return firstEvent(rows)
}

// firstEvent reads the first scanned event, if any.
func firstEvent(rows *sql.Rows) (Event, bool, error) {
	list, err := scanEvents(rows)
	if err != nil || len(list) == 0 {
		return Event{}, false, err
	}
	return list[0], true, nil
}

// ListTenantSince returns the tenant's events stored at or after since, in no particular order. It
// reads one tenant only: the default workspace and other tenants never appear. The tenant
// feedback analytics (pkg/insights) is its only caller.
func (r *InMemoryRepository) ListTenantSince(ctx context.Context, tenantID string, since time.Time) ([]Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Event
	for _, e := range r.events {
		if !e.IsDefaultTenant() && e.TenantID == tenantID && !e.CreatedAt.Before(since) {
			out = append(out, e)
		}
	}
	return out, nil
}
