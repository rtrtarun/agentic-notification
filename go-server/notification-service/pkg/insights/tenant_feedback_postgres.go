package insights

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// feedbackGroupsSQL is the whole report in one statement.
//
//   - Population: the tenant's events stored at or after $2. tenant_id <> 'default' keeps the
//     console out even if a caller passed it.
//   - Labels: a LEFT JOIN LATERAL over payload.labels. It only expands a JSON array, and only its
//     string items; a scalar, an object or an array with no strings gives the one NULL label.
//     DISTINCT collapses a label repeated inside one notification.
//   - Signals: a LEFT JOIN of the tenant's attributed feedback (event_id = e.id; unattributed rows
//     have an empty event_id and never match). COUNT(DISTINCT e.id) counts a notification once
//     however many signals or users repeat it.
//   - ORDER BY uses the C collation so the order matches the memory store's bytewise order.
const feedbackGroupsSQL = `
SELECT e.event_type, lb.label,
       COUNT(DISTINCT e.id) FILTER (WHERE e.decision_status IN ('sent', 'queued')) AS delivered,
       COUNT(DISTINCT e.id) FILTER (WHERE f.action = 'acted')     AS acted,
       COUNT(DISTINCT e.id) FILTER (WHERE f.action = 'dismissed') AS dismissed,
       COUNT(DISTINCT e.id) FILTER (WHERE f.action = 'muted')     AS muted,
       COUNT(DISTINCT e.id) FILTER (WHERE f.action = 'snoozed')   AS snoozed,
       COUNT(DISTINCT e.recipient_id)                             AS users
FROM events e
LEFT JOIN LATERAL (
    SELECT DISTINCT l.elem #>> '{}' AS label
    FROM jsonb_array_elements(
             CASE WHEN jsonb_typeof(e.payload->'labels') = 'array' THEN e.payload->'labels' ELSE '[]'::jsonb END
         ) AS l(elem)
    WHERE jsonb_typeof(l.elem) = 'string'
) lb ON TRUE
LEFT JOIN feedback f
       ON f.tenant_id = e.tenant_id AND f.event_id = e.id
      AND f.action IN ('acted', 'dismissed', 'muted', 'snoozed')
WHERE e.tenant_id = $1 AND e.tenant_id <> 'default' AND e.created_at >= $2
GROUP BY e.event_type, lb.label
ORDER BY e.event_type COLLATE "C", lb.label COLLATE "C" NULLS FIRST
LIMIT $3`

// Queryer is the part of *sql.DB the PostgreSQL store needs.
type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// PostgresTenantFeedbackStore counts feedback with one query over the events and feedback tables.
type PostgresTenantFeedbackStore struct{ db Queryer }

// NewPostgresTenantFeedbackStore wraps a database handle.
func NewPostgresTenantFeedbackStore(db Queryer) *PostgresTenantFeedbackStore {
	return &PostgresTenantFeedbackStore{db: db}
}

// FeedbackGroups implements TenantFeedbackStore.
func (p *PostgresTenantFeedbackStore) FeedbackGroups(ctx context.Context, tenantID string, since time.Time, limit int) ([]FeedbackGroup, error) {
	rows, err := p.db.QueryContext(ctx, feedbackGroupsSQL, tenantID, since, int64(limit))
	if err != nil {
		return nil, fmt.Errorf("query feedback groups: %w", err)
	}
	defer rows.Close()
	var out []FeedbackGroup
	for rows.Next() {
		var (
			g     FeedbackGroup
			label sql.NullString
		)
		if err := rows.Scan(&g.EventType, &label, &g.Delivered, &g.Acted, &g.Dismissed, &g.Muted, &g.Snoozed, &g.Users); err != nil {
			return nil, fmt.Errorf("scan feedback group: %w", err)
		}
		if label.Valid {
			g.Label = &label.String
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read feedback groups: %w", err)
	}
	return out, nil
}
