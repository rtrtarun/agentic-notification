package insights

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/inbox"
)

// PostgresStore computes analytics in SQL over every retained event of one workspace, and
// reads the newest rows of the activity feed. Each query starts from inbox.VisibleFrom, so
// it keeps to the workspace tenant and leaves deleted notifications out.
type PostgresStore struct {
	db     inbox.SQLExecutor
	inbox  *inbox.PostgresStore
	tenant string
}

// NewPostgresStore builds a PostgresStore on db for the console workspace.
func NewPostgresStore(db inbox.SQLExecutor) *PostgresStore {
	return &PostgresStore{db: db, inbox: inbox.NewPostgresStore(db), tenant: event.DefaultTenant}
}

// ForTenant returns a store on the same database for workspace tenantID: event.DefaultTenant
// or a hosted tenant id (event.IsHostedTenant).
func (p *PostgresStore) ForTenant(tenantID string) (*PostgresStore, error) {
	scoped, err := p.inbox.ForTenant(tenantID)
	if err != nil {
		return nil, err
	}
	return &PostgresStore{db: p.db, inbox: scoped, tenant: tenantID}, nil
}

// Recent implements Store.
func (p *PostgresStore) Recent(ctx context.Context, limit int) ([]inbox.Item, error) {
	return p.inbox.Recent(ctx, limit)
}

// ByIDs implements Store.
func (p *PostgresStore) ByIDs(ctx context.Context, ids []string) ([]inbox.Item, error) {
	return p.inbox.ByIDs(ctx, ids)
}

// rangeFilter keeps the events that Analyze counts: created at or after $1 and at or before $2.
const rangeFilter = ` AND e.created_at >= $1::timestamptz AND e.created_at <= $2::timestamptz`

// createdMicros is the creation time as whole microseconds since the epoch. Events keep microseconds.
const createdMicros = `(EXTRACT(EPOCH FROM e.created_at) * 1000000)::bigint`

// readSeconds is the whole seconds from arrival to the read, as Analyze counts them.
const readSeconds = `floor(EXTRACT(EPOCH FROM (s.read_at - e.created_at)))::bigint`

// readCondition keeps the reads that happened at or after the arrival.
const readCondition = `s.read_at IS NOT NULL AND s.read_at >= e.created_at`

// Row kinds of analyticsSQL.
const (
	kindTotals     = "totals"
	kindSeries     = "series"
	kindMedian     = "median"
	kindSource     = "source"
	kindRepository = "repository"
	kindEvent      = "event"
)

// totalsColumns is the number of counts in the totals row.
const totalsColumns = 15

// analyticsSQL reads the range once into a materialized CTE and answers from it: one totals row,
// the series rows, the median row and the rows of the three top lists. The result has the columns
// kind, name, idx and counts. $3 is the start of the range in nanoseconds, $4 the width of a
// bucket in nanoseconds and $5 the last bucket. An event at the end of the range goes into the
// last bucket, as in Analyze. Ties in a top list break by the bytes of the name, as in Analyze.
func analyticsSQL(visible string) string {
	top := func(kind, column, extra string) string {
		return `(SELECT '` + kind + `', name, 0::bigint, ARRAY[n] FROM (SELECT ` + column + ` AS name, COUNT(*) AS n FROM r` + extra +
			` GROUP BY 1) g ORDER BY n DESC, name COLLATE "C" LIMIT ` + fmt.Sprint(topN) + `)`
	}
	return `WITH r AS MATERIALIZED (
	SELECT ` + inbox.LevelSQL + ` AS level, ` + inbox.OutcomeSQL + ` AS outcome,
		e.source AS source, COALESCE(e.repository, '') AS repository, e.event_type AS event_type,
		s.read_at IS NOT NULL AS is_read, (` + readCondition + `) AS counted_read,
		CASE WHEN ` + readCondition + ` THEN ` + readSeconds + ` END AS secs,
		s.acknowledged_at IS NOT NULL AS acknowledged, s.resolved_at IS NOT NULL AS resolved,
		LEAST((` + createdMicros + ` * 1000 - $3::bigint) / $4::bigint, $5::bigint) AS bucket` +
		visible + rangeFilter + `)
SELECT '` + kindTotals + `', '', 0::bigint, ARRAY[COUNT(*),
	COUNT(*) FILTER (WHERE level = 'critical'),
	COUNT(*) FILTER (WHERE level = 'high'),
	COUNT(*) FILTER (WHERE level = 'normal'),
	COUNT(*) FILTER (WHERE level NOT IN ('critical', 'high', 'normal')),
	COUNT(*) FILTER (WHERE outcome = 'delivered'),
	COUNT(*) FILTER (WHERE outcome = 'held'),
	COUNT(*) FILTER (WHERE outcome = 'suppressed'),
	COUNT(*) FILTER (WHERE outcome = 'merged'),
	COUNT(*) FILTER (WHERE outcome NOT IN ('delivered', 'held', 'suppressed', 'merged')),
	COUNT(*) FILTER (WHERE NOT is_read),
	COUNT(*) FILTER (WHERE counted_read),
	COUNT(*) FILTER (WHERE acknowledged),
	COUNT(*) FILTER (WHERE resolved),
	COUNT(*) FILTER (WHERE level = 'critical' AND NOT acknowledged AND NOT resolved)] FROM r
UNION ALL SELECT '` + kindSeries + `', level, bucket, ARRAY[COUNT(*)] FROM r GROUP BY level, bucket
UNION ALL SELECT '` + kindMedian + `', '', 0::bigint, ARRAY[(SELECT secs FROM r WHERE counted_read
	ORDER BY secs OFFSET (SELECT COUNT(*) / 2 FROM r WHERE counted_read) LIMIT 1)]
UNION ALL ` + top(kindSource, "source", "") + `
UNION ALL ` + top(kindRepository, "repository", ` WHERE repository <> ''`) + `
UNION ALL ` + top(kindEvent, "event_type", "")
}

// Analytics implements Store. It runs one statement over the whole range.
func (p *PostgresStore) Analytics(ctx context.Context, r Range, now time.Time) (Analytics, error) {
	spec, ok := specs[r]
	if !ok {
		return Analytics{}, ErrInvalidRange
	}
	from := now.Add(-spec.span)
	width := spec.span / time.Duration(spec.buckets)
	out := Analytics{
		Range: r, From: from, To: now, BucketSeconds: int64(width / time.Second),
		Series: make([]Bucket, spec.buckets),
	}
	for i := range out.Series {
		out.Series[i].Start = from.Add(time.Duration(i) * width)
	}
	// Events keep microseconds, so the bounds are rounded inwards to them.
	low := from.Truncate(time.Microsecond)
	if low.Before(from) {
		low = low.Add(time.Microsecond)
	}
	visible := inbox.VisibleFrom(p.tenant)

	rows, err := p.db.QueryContext(ctx, analyticsSQL(visible),
		low, now.Truncate(time.Microsecond), from.UnixNano(), int64(width), int64(spec.buckets-1))
	if err != nil {
		return Analytics{}, fmt.Errorf("compute analytics: %w", err)
	}
	defer rows.Close()
	out.TopSources, out.TopRepositories, out.TopEvents = []Ranked{}, []Ranked{}, []Ranked{}
	var median sql.NullInt64
	for rows.Next() {
		var kind, name string
		var idx int64
		var counts []sql.NullInt64
		if err := rows.Scan(&kind, &name, &idx, pq.Array(&counts)); err != nil {
			return Analytics{}, fmt.Errorf("compute analytics: %w", err)
		}
		if len(counts) == 0 {
			continue
		}
		n := counts[0].Int64
		switch kind {
		case kindTotals:
			if len(counts) != totalsColumns {
				return Analytics{}, fmt.Errorf("compute analytics: totals row has %d counts", len(counts))
			}
			fillTotals(&out, counts)
		case kindSeries:
			addSeries(out.Series, name, idx, int(n))
		case kindMedian:
			median = counts[0]
		case kindSource:
			out.TopSources = append(out.TopSources, Ranked{Name: name, Count: int(n)})
		case kindRepository:
			out.TopRepositories = append(out.TopRepositories, Ranked{Name: name, Count: int(n)})
		case kindEvent:
			out.TopEvents = append(out.TopEvents, Ranked{Name: name, Count: int(n)})
		}
	}
	if err := rows.Err(); err != nil {
		return Analytics{}, fmt.Errorf("compute analytics: %w", err)
	}
	if median.Valid && out.Attention.ReadCount > 0 {
		out.Attention.MedianReadSeconds = &median.Int64
	}
	return out, nil
}

// fillTotals sets the totals and the counts of the attention summary from the totals row.
func fillTotals(out *Analytics, n []sql.NullInt64) {
	v := func(i int) int { return int(n[i].Int64) }
	t := &out.Totals
	t.Events, t.Critical, t.High, t.Normal, t.Low = v(0), v(1), v(2), v(3), v(4)
	t.Delivered, t.Held, t.Suppressed, t.Merged, t.Recorded = v(5), v(6), v(7), v(8), v(9)
	t.Unread = v(10)
	a := &out.Attention
	a.ReadCount, a.Acknowledged, a.Resolved, a.OpenCritical = v(11), v(12), v(13), v(14)
	a.Interruptions = t.Delivered
	a.HeldBack = t.Events - t.Delivered
	if t.Events > 0 {
		a.HeldBackPercent = float64(a.HeldBack) * 100 / float64(t.Events)
	}
}

// addSeries adds count to the bucket of level. A bucket out of range is left out.
func addSeries(buckets []Bucket, level string, idx int64, count int) {
	if idx < 0 || idx >= int64(len(buckets)) {
		return
	}
	b := &buckets[idx]
	switch inbox.Level(level) {
	case inbox.LevelCritical:
		b.Critical += count
	case inbox.LevelHigh:
		b.High += count
	case inbox.LevelNormal:
		b.Normal += count
	default:
		b.Low += count
	}
}

// one scans the single row of an aggregate query.
func (p *PostgresStore) one(ctx context.Context, query string, args []any, dest ...any) error {
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	if err := rows.Scan(dest...); err != nil {
		return err
	}
	return rows.Err()
}
