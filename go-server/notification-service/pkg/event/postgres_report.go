package event

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// recentTraceIDsQuery orders the runs by their newest step. It reads events_trace_steps_idx.
func recentTraceIDsQuery(inTenant string) string {
	return `SELECT trace_id FROM events
	WHERE ` + inTenant + ` AND trace_id IS NOT NULL
	GROUP BY trace_id
	ORDER BY MAX(created_at) DESC, trace_id COLLATE "C"
	LIMIT $1`
}

func traceStepsQuery(inTenant string) string {
	return `SELECT ` + eventColumns + ` FROM events
	WHERE ` + inTenant + ` AND trace_id IS NOT NULL AND trace_id = ANY($1)
	ORDER BY created_at, id COLLATE "C"`
}

// heldQuery has the predicate of the partial index events_held_idx, so the statement can use it.
// The range on created_at bounds the index scan. The second clause keeps, at the start time, only
// the ids after the cursor id ($3). An empty cursor id keeps none of the start time.
func heldQuery(inTenant string) string {
	return `SELECT ` + eventColumns + ` FROM events
	WHERE ` + inTenant + `
	  AND decision_status IN ('digest','delayed','budget_exceeded')
	  AND merged_into IS NULL
	  AND attention_class <> 'critical'
	  AND created_at >= $1 AND created_at <= $2
	  AND (created_at > $1 OR ($3::text <> '' AND id COLLATE "C" > $3::text))
	ORDER BY created_at, id COLLATE "C"
	LIMIT $4`
}

// sourceTypesQuery counts each event type. The window sum is taken before LIMIT, so it is the
// total of every type.
func sourceTypesQuery(inTenant string) string {
	return `SELECT event_type, COUNT(*), (SUM(COUNT(*)) OVER ())::bigint FROM events
	WHERE ` + inTenant + ` AND source = $1
	GROUP BY event_type
	ORDER BY COUNT(*) DESC, event_type COLLATE "C"
	LIMIT $2`
}

func sourceLastQuery(inTenant string) string {
	return `SELECT event_type, created_at FROM events
	WHERE ` + inTenant + ` AND source = $1
	ORDER BY created_at DESC, id COLLATE "C"
	LIMIT 1`
}

// RecentTraceIDs implements ReportReader.
func (r *PostgresRepository) RecentTraceIDs(ctx context.Context, limit int) ([]string, error) {
	if limit < 1 {
		return nil, nil
	}
	rows, err := r.queryer.QueryContext(ctx, recentTraceIDsQuery(r.inTenant()), int64(limit))
	if err != nil {
		return nil, fmt.Errorf("list recent traces: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list recent traces: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list recent traces: %w", err)
	}
	return ids, nil
}

// TraceSteps implements ReportReader.
func (r *PostgresRepository) TraceSteps(ctx context.Context, traceIDs []string) ([]Event, error) {
	wanted := uniqueStorable(traceIDs)
	if len(wanted) == 0 {
		return nil, ctx.Err()
	}
	rows, err := r.queryer.QueryContext(ctx, traceStepsQuery(r.inTenant()), pq.Array(wanted))
	if err != nil {
		return nil, fmt.Errorf("read trace steps: %w", err)
	}
	out, err := scanEvents(rows)
	if err != nil {
		return nil, fmt.Errorf("read trace steps: %w", err)
	}
	return out, nil
}

// Held implements ReportReader.
func (r *PostgresRepository) Held(ctx context.Context, after HeldCursor, to time.Time, limit int) ([]Event, error) {
	if limit < 1 {
		return nil, nil
	}
	// PostgreSQL rounds a finer time to the nearest microsecond. Truncated bounds select the
	// same stored times as the exact ones.
	rows, err := r.queryer.QueryContext(ctx, heldQuery(r.inTenant()),
		after.At.Truncate(time.Microsecond), to.Truncate(time.Microsecond), after.ID, int64(limit))
	if err != nil {
		return nil, fmt.Errorf("read held events: %w", err)
	}
	out, err := scanEvents(rows)
	if err != nil {
		return nil, fmt.Errorf("read held events: %w", err)
	}
	return out, nil
}

// SourceSummary implements ReportReader.
func (r *PostgresRepository) SourceSummary(ctx context.Context, source string, topN int) (SourceSummary, error) {
	var out SourceSummary
	if !Storable(source) {
		return out, ctx.Err()
	}
	// At least one row is read, so the total is known even when no type is wanted.
	rows, err := r.queryer.QueryContext(ctx, sourceTypesQuery(r.inTenant()), source, int64(max(topN, 1)))
	if err != nil {
		return out, fmt.Errorf("count events of a source: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c TypeCount
		if err := rows.Scan(&c.EventType, &c.Count, &out.Total); err != nil {
			return SourceSummary{}, fmt.Errorf("count events of a source: %w", err)
		}
		if len(out.Top) < topN {
			out.Top = append(out.Top, c)
		}
	}
	if err := rows.Err(); err != nil {
		return SourceSummary{}, fmt.Errorf("count events of a source: %w", err)
	}

	last, err := r.queryer.QueryContext(ctx, sourceLastQuery(r.inTenant()), source)
	if err != nil {
		return SourceSummary{}, fmt.Errorf("read the last event of a source: %w", err)
	}
	defer last.Close()
	if last.Next() {
		var at sql.NullTime
		if err := last.Scan(&out.LastType, &at); err != nil {
			return SourceSummary{}, fmt.Errorf("read the last event of a source: %w", err)
		}
		out.LastAt = &at.Time
	}
	if err := last.Err(); err != nil {
		return SourceSummary{}, fmt.Errorf("read the last event of a source: %w", err)
	}
	return out, nil
}
