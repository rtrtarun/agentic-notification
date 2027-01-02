package insights

import (
	"context"
	"database/sql"
	"fmt"
	"time"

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

// totalsSQL counts the range once. The level and outcome expressions are those of the inbox.
func totalsSQL(visible string) string {
	return `SELECT COUNT(*),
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
	COUNT(*) FILTER (WHERE level = 'critical' AND NOT acknowledged AND NOT resolved)
FROM (SELECT ` + inbox.LevelSQL + ` AS level, ` + inbox.OutcomeSQL + ` AS outcome,
	s.read_at IS NOT NULL AS is_read, (` + readCondition + `) AS counted_read,
	s.acknowledged_at IS NOT NULL AS acknowledged, s.resolved_at IS NOT NULL AS resolved` +
		visible + rangeFilter + `) v`
}

// seriesSQL counts the range by bucket and level. $3 is the start of the range in nanoseconds,
// $4 the width of a bucket in nanoseconds and $5 the last bucket. An event at the end of the
// range goes into the last bucket, as in Analyze.
func seriesSQL(visible string) string {
	return `SELECT LEAST((` + createdMicros + ` * 1000 - $3::bigint) / $4::bigint, $5::bigint) AS bucket,
	` + inbox.LevelSQL + ` AS level, COUNT(*)` + visible + rangeFilter + ` GROUP BY 1, 2`
}

// medianSQL reads the value that Analyze picks: in the sorted read times, the one at index count/2.
func medianSQL(visible string) string {
	return `WITH r AS (SELECT ` + readSeconds + ` AS secs` + visible + rangeFilter + ` AND ` + readCondition + `)
SELECT secs FROM r ORDER BY secs OFFSET (SELECT COUNT(*) / 2 FROM r) LIMIT 1`
}

// topSQL lists the topN names of the three top lists by count, ties by the bytes of the name,
// which is the order of Analyze. Empty repositories are not counted.
func topSQL(visible string) string {
	list := func(kind, column, extra string) string {
		return fmt.Sprintf(`(SELECT '%s' AS kind, name, n FROM (SELECT %s AS name, COUNT(*) AS n`+visible+rangeFilter+extra+
			` GROUP BY 1) g ORDER BY n DESC, name COLLATE "C" LIMIT %d)`, kind, column, topN)
	}
	repository := `COALESCE(e.repository, '')`
	return `SELECT kind, name, n FROM (` + list("source", "e.source", "") + ` UNION ALL ` +
		list("repository", repository, ` AND `+repository+` <> ''`) + ` UNION ALL ` +
		list("event", "e.event_type", "") + `) u ORDER BY kind, n DESC, name COLLATE "C"`
}

// Analytics implements Store. It runs a few aggregate statements over the whole range.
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
	bounds := []any{low, now.Truncate(time.Microsecond)}
	visible := inbox.VisibleFrom(p.tenant)

	var n [15]int64
	dest := make([]any, len(n))
	for i := range n {
		dest[i] = &n[i]
	}
	if err := p.one(ctx, totalsSQL(visible), bounds, dest...); err != nil {
		return Analytics{}, fmt.Errorf("count analytics totals: %w", err)
	}
	t := &out.Totals
	t.Events, t.Critical, t.High, t.Normal, t.Low = int(n[0]), int(n[1]), int(n[2]), int(n[3]), int(n[4])
	t.Delivered, t.Held, t.Suppressed, t.Merged, t.Recorded = int(n[5]), int(n[6]), int(n[7]), int(n[8]), int(n[9])
	t.Unread = int(n[10])
	a := &out.Attention
	a.ReadCount, a.Acknowledged, a.Resolved, a.OpenCritical = int(n[11]), int(n[12]), int(n[13]), int(n[14])
	a.Interruptions = t.Delivered
	a.HeldBack = t.Events - t.Delivered
	if t.Events > 0 {
		a.HeldBackPercent = float64(a.HeldBack) * 100 / float64(t.Events)
	}

	if err := p.series(ctx, visible, append(bounds, from.UnixNano(), int64(width), int64(spec.buckets-1)), out.Series); err != nil {
		return Analytics{}, err
	}
	if a.ReadCount > 0 {
		var median int64
		if err := p.one(ctx, medianSQL(visible), bounds, &median); err != nil {
			return Analytics{}, fmt.Errorf("read analytics median: %w", err)
		}
		a.MedianReadSeconds = &median
	}
	if err := p.tops(ctx, visible, bounds, &out); err != nil {
		return Analytics{}, err
	}
	return out, nil
}

// series fills the buckets from the grouped counts.
func (p *PostgresStore) series(ctx context.Context, visible string, args []any, buckets []Bucket) error {
	rows, err := p.db.QueryContext(ctx, seriesSQL(visible), args...)
	if err != nil {
		return fmt.Errorf("count analytics series: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var idx, count int64
		var level string
		if err := rows.Scan(&idx, &level, &count); err != nil {
			return fmt.Errorf("count analytics series: %w", err)
		}
		if idx < 0 || idx >= int64(len(buckets)) {
			continue
		}
		b := &buckets[idx]
		switch inbox.Level(level) {
		case inbox.LevelCritical:
			b.Critical += int(count)
		case inbox.LevelHigh:
			b.High += int(count)
		case inbox.LevelNormal:
			b.Normal += int(count)
		default:
			b.Low += int(count)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("count analytics series: %w", err)
	}
	return nil
}

// tops reads the three top lists. A list with no rows stays empty, not nil, as in Analyze.
func (p *PostgresStore) tops(ctx context.Context, visible string, args []any, out *Analytics) error {
	out.TopSources, out.TopRepositories, out.TopEvents = []Ranked{}, []Ranked{}, []Ranked{}
	rows, err := p.db.QueryContext(ctx, topSQL(visible), args...)
	if err != nil {
		return fmt.Errorf("count analytics top lists: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, name string
		var count int64
		if err := rows.Scan(&kind, &name, &count); err != nil {
			return fmt.Errorf("count analytics top lists: %w", err)
		}
		entry := Ranked{Name: name, Count: int(count)}
		switch kind {
		case "source":
			out.TopSources = append(out.TopSources, entry)
		case "repository":
			out.TopRepositories = append(out.TopRepositories, entry)
		default:
			out.TopEvents = append(out.TopEvents, entry)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("count analytics top lists: %w", err)
	}
	return nil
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
