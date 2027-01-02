package inbox

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/agentpulse/notification-service/pkg/event"
)

// PostgresStore answers inbox queries in SQL, over events joined with
// notification_state. Every query keeps to the store's workspace tenant.
type PostgresStore struct {
	db    SQLExecutor
	state *PostgresRepository
	// tenant is the workspace. NewPostgresStore sets event.DefaultTenant.
	tenant string
}

// NewPostgresStore builds a PostgresStore on db for the console workspace.
func NewPostgresStore(db SQLExecutor) *PostgresStore {
	return &PostgresStore{db: db, state: NewPostgresRepository(db), tenant: event.DefaultTenant}
}

// ForTenant returns a store on the same database for workspace tenantID: event.DefaultTenant
// or a hosted tenant id (event.IsHostedTenant).
func (p *PostgresStore) ForTenant(tenantID string) (*PostgresStore, error) {
	state, err := p.state.ForTenant(tenantID)
	if err != nil {
		return nil, err
	}
	return &PostgresStore{db: p.db, state: state, tenant: tenantID}, nil
}

// visibleFrom is the set every inbox query starts from: the workspace's events
// with their state, deleted notifications left out.
func (p *PostgresStore) visibleFrom() string {
	return visibleFrom(p.tenant)
}

func visibleFrom(tenant string) string {
	return ` FROM events e LEFT JOIN notification_state s ON s.event_id = e.id
	WHERE e.tenant_id = ` + pq.QuoteLiteral(tenant) + ` AND s.deleted_at IS NULL`
}

// recordColumns is the column list scanRecords reads. The payload is not selected.
const recordColumns = `e.id, e.source, e.event_type, e.repository, e.attention_class,
	e.decision_status, e.decision_reason, e.decision_model_version, e.decision_confidence, e.decision_matched_rule,
	e.dedup_key, e.thread_id, e.merged_into, e.created_at,
	s.read_at, s.archived_at, s.acknowledged_at, s.resolved_at, s.snoozed_until, s.priority_override, s.updated_at`

// levelExpr is LevelOf in SQL: critical first, so no override can lower it.
const levelExpr = `(CASE
	WHEN e.attention_class = 'critical' THEN 'critical'
	WHEN COALESCE(s.priority_override, '') <> '' THEN s.priority_override
	WHEN e.attention_class = 'background' THEN 'low'
	WHEN e.decision_status = 'sent' THEN 'high'
	ELSE 'normal' END)`

// rankExpr is levelRank in SQL.
const rankExpr = `(CASE ` + levelExpr + ` WHEN 'critical' THEN 0 WHEN 'high' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END)`

// outcomeExpr is OutcomeOf in SQL.
const outcomeExpr = `(CASE
	WHEN COALESCE(e.merged_into, '') <> '' OR e.decision_status = 'merged' THEN 'merged'
	WHEN e.decision_status = 'sent' THEN 'delivered'
	WHEN e.decision_status IN ('queued', 'delayed', 'digest') THEN 'held'
	WHEN e.decision_status = 'budget_exceeded' THEN 'suppressed'
	ELSE 'recorded' END)`

// searchExpr is searchText in SQL. The decision's parts count only when the event has a decision.
const searchExpr = `lower(e.id || ' ' || e.source || ' ' || replace(e.event_type, '_', ' ') || ' ' || e.event_type
	|| ' ' || COALESCE(e.repository, '') || ' ' || ` + levelExpr + ` || ' ' || ` + outcomeExpr + `
	|| CASE WHEN e.decision_status IS NULL AND e.decision_reason IS NULL THEN ''
		ELSE ' ' || COALESCE(e.decision_status, '') || ' ' || COALESCE(e.decision_reason, '')
			|| ' ' || COALESCE(e.decision_matched_rule, '') END)`

// newestOrder is the default order; events_tenant_created_id_idx serves it.
const newestOrder = `e.created_at DESC, e.id COLLATE "C" DESC`

// orderBy is sortItems in SQL.
func orderBy(sortOrder string) string {
	switch sortOrder {
	case SortOldest:
		return `e.created_at, e.id COLLATE "C"`
	case SortPriority:
		return rankExpr + `, ` + newestOrder
	case SortLowest:
		return rankExpr + ` DESC, ` + newestOrder
	case SortUpdated:
		return `GREATEST(e.created_at, s.updated_at) DESC, ` + newestOrder
	default:
		return newestOrder
	}
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// filter builds the conditions of q after visibleFrom. ok is false when q asks for
// text that no stored row can hold, so the page is empty.
func filter(q Query) (where string, args []any, ok bool, err error) {
	after, err := cursorOf(q)
	if err != nil {
		return "", nil, false, err
	}
	var b strings.Builder
	add := func(condition string, values ...any) {
		places := make([]any, len(values))
		for i, v := range values {
			args = append(args, v)
			places[i] = len(args)
		}
		b.WriteString(" AND ")
		fmt.Fprintf(&b, condition, places...)
	}

	if q.Archived {
		add(`s.archived_at IS NOT NULL`)
	} else {
		add(`s.archived_at IS NULL`)
	}
	if !containsOutcome(q.Outcomes, OutcomeMerged) {
		add(`(e.merged_into IS NULL OR e.merged_into = '')`)
	}
	if q.Read != nil {
		if *q.Read {
			add(`s.read_at IS NOT NULL`)
		} else {
			add(`s.read_at IS NULL`)
		}
	}
	if len(q.Priorities) > 0 {
		add(levelExpr+` = ANY($%d)`, pq.Array(texts(q.Priorities)))
	}
	if len(q.Outcomes) > 0 {
		add(outcomeExpr+` = ANY($%d)`, pq.Array(texts(q.Outcomes)))
	}
	terms := strings.Fields(strings.ToLower(q.Text))
	for _, value := range append([]string{q.Source, q.Repository}, terms...) {
		if !event.Storable(value) {
			return "", nil, false, nil
		}
	}
	if q.Source != "" {
		add(`lower(e.source) = lower($%d)`, q.Source)
	}
	if q.Repository != "" {
		add(`lower(COALESCE(e.repository, '')) = lower($%d)`, q.Repository)
	}
	// Events are stored to the microsecond, so the bounds are rounded inwards to it.
	if q.From != nil {
		from := q.From.Truncate(time.Microsecond)
		if from.Before(*q.From) {
			from = from.Add(time.Microsecond)
		}
		add(`e.created_at >= $%d::timestamptz`, from)
	}
	if q.To != nil {
		add(`e.created_at <= $%d::timestamptz`, q.To.Truncate(time.Microsecond))
	}
	if len(terms) > 0 {
		patterns := make([]string, len(terms))
		for i, t := range terms {
			patterns[i] = "%" + likeEscaper.Replace(t) + "%"
		}
		add(searchExpr+` LIKE ALL($%d)`, pq.Array(patterns))
	}
	if after != nil {
		at, id, op := after.Bound()
		add(`(e.created_at, e.id COLLATE "C") `+op+` ($%d::timestamptz, $%d::text)`, at, id)
	}
	return b.String(), args, true, nil
}

func texts[T ~string](values []T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}

// Page implements Store: one statement counts the matches, a second reads the page.
func (p *PostgresStore) Page(ctx context.Context, q Query) (Page, error) {
	after, err := cursorOf(q)
	if err != nil {
		return Page{}, err
	}
	where, args, ok, err := filter(q)
	if err != nil {
		return Page{}, err
	}
	var total int64
	if ok {
		if err := p.one(ctx, `SELECT COUNT(*)`+p.visibleFrom()+where, args, &total); err != nil {
			return Page{}, fmt.Errorf("count notifications: %w", err)
		}
	}
	size, number, offset := window(q, total, after)
	if total == 0 {
		return pageOf(q, nil, 0, number, size, false), nil
	}
	// One row more than the page shows whether older matches follow.
	args = append(args, int64(size)+1, offset)
	records, err := p.records(ctx, `SELECT `+recordColumns+p.visibleFrom()+where+
		fmt.Sprintf(` ORDER BY %s LIMIT $%d OFFSET $%d`, orderBy(q.Sort), len(args)-1, len(args)), args...)
	if err != nil {
		return Page{}, fmt.Errorf("list notifications: %w", err)
	}
	more := len(records) > size
	if more {
		records = records[:size]
	}
	repeats, err := p.repeats(ctx, records)
	if err != nil {
		return Page{}, err
	}
	return pageOf(q, items(records, repeats), total, number, size, more), nil
}

func items(records []Record, repeats map[string]int) []Item {
	out := make([]Item, 0, len(records))
	for _, rec := range records {
		out = append(out, itemOf(rec, repeats[rec.Event.ID]))
	}
	return out
}

// countsQuery is one aggregate over the visible notifications. A live row is
// neither archived nor a merged repeat.
func countsQuery(visible string) string {
	return `SELECT
	COUNT(*) FILTER (WHERE live),
	COUNT(*) FILTER (WHERE live AND unread),
	COUNT(*) FILTER (WHERE live AND level = 'critical'),
	COUNT(*) FILTER (WHERE live AND level = 'high'),
	COUNT(*) FILTER (WHERE live AND level = 'normal'),
	COUNT(*) FILTER (WHERE live AND level NOT IN ('critical', 'high', 'normal')),
	COUNT(*) FILTER (WHERE live AND outcome = 'held'),
	COUNT(*) FILTER (WHERE live AND outcome = 'delivered'),
	COUNT(*) FILTER (WHERE live AND outcome = 'suppressed'),
	COUNT(*) FILTER (WHERE archived)
FROM (SELECT
	s.archived_at IS NOT NULL AS archived,
	s.archived_at IS NULL AND (e.merged_into IS NULL OR e.merged_into = '') AS live,
	s.read_at IS NULL AND (s.snoozed_until IS NULL OR s.snoozed_until <= $1::timestamptz) AS unread,
	` + levelExpr + ` AS level,
	` + outcomeExpr + ` AS outcome` + visible + `) v`
}

// Counts implements Store.
func (p *PostgresStore) Counts(ctx context.Context, now time.Time) (Counts, error) {
	var n [10]int64
	dest := make([]any, len(n))
	for i := range n {
		dest[i] = &n[i]
	}
	if err := p.one(ctx, countsQuery(p.visibleFrom()), []any{now}, dest...); err != nil {
		return Counts{}, fmt.Errorf("count notification tabs: %w", err)
	}
	return Counts{
		All: int(n[0]), Unread: int(n[1]), Critical: int(n[2]), High: int(n[3]), Normal: int(n[4]),
		Low: int(n[5]), Held: int(n[6]), Delivered: int(n[7]), Suppressed: int(n[8]), Archived: int(n[9]),
	}, nil
}

// Find implements Store.
func (p *PostgresStore) Find(ctx context.Context, id string) (Record, error) {
	if !event.Storable(id) {
		return Record{}, ErrNotFound
	}
	records, err := p.records(ctx, `SELECT `+recordColumns+p.visibleFrom()+` AND e.id = $1`, id)
	if err != nil {
		return Record{}, fmt.Errorf("find notification: %w", err)
	}
	if len(records) == 0 {
		return Record{}, ErrNotFound
	}
	return records[0], nil
}

// relatedQuery finds the newest events that share the thread, the dedup key or the
// repository of self, as a UNION of one bounded index probe each. It returns an empty
// query when self shares nothing.
func relatedQuery(visible string, self event.Event) (string, []any) {
	args := []any{self.ID}
	var probes []string
	for _, probe := range []struct{ column, value string }{
		{"thread_id", self.ThreadID}, {"dedup_key", self.DedupKey}, {"repository", self.Repository},
	} {
		if probe.value == "" {
			continue
		}
		args = append(args, probe.value)
		probes = append(probes, fmt.Sprintf(`(SELECT e.id, e.created_at%s AND e.id <> $1 AND e.%s = $%d ORDER BY %s LIMIT %d)`,
			visible, probe.column, len(args), newestOrder, maxRelated))
	}
	if len(probes) == 0 {
		return "", nil
	}
	return `SELECT ` + recordColumns + visible + ` AND e.id IN (SELECT r.id FROM (` +
		strings.Join(probes, " UNION ") +
		fmt.Sprintf(`) r ORDER BY r.created_at DESC, r.id COLLATE "C" DESC LIMIT %d) ORDER BY %s`, maxRelated, newestOrder), args
}

// Get implements Store.
func (p *PostgresStore) Get(ctx context.Context, id string) (Detail, error) {
	self, err := p.Find(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	recorded, err := p.state.Trail(ctx, id)
	if err != nil {
		return Detail{}, fmt.Errorf("read notification trail: %w", err)
	}
	var related []Record
	if query, args := relatedQuery(p.visibleFrom(), self.Event); query != "" {
		if related, err = p.records(ctx, query, args...); err != nil {
			return Detail{}, fmt.Errorf("find related notifications: %w", err)
		}
	}
	repeats, err := p.repeats(ctx, append([]Record{self}, related...))
	if err != nil {
		return Detail{}, err
	}
	return detailOf(self, repeats[id], recorded, items(related, repeats)), nil
}

// markAllReadQuery writes every unread row in one statement. The condition on the
// update leaves a row alone that another request read, archived or deleted meanwhile.
// The order makes two concurrent runs lock rows in the same sequence.
func markAllReadQuery(visible string) string {
	return `INSERT INTO notification_state (event_id, read_at, updated_at)
	SELECT e.id, $1::timestamptz, $1::timestamptz` + visible + ` AND s.read_at IS NULL AND s.archived_at IS NULL
	ORDER BY e.id
	ON CONFLICT (event_id) DO UPDATE SET read_at = EXCLUDED.read_at, updated_at = EXCLUDED.updated_at
	WHERE notification_state.read_at IS NULL AND notification_state.archived_at IS NULL
		AND notification_state.deleted_at IS NULL`
}

// MarkAllRead implements Store.
func (p *PostgresStore) MarkAllRead(ctx context.Context, now time.Time) (int, error) {
	res, err := p.db.ExecContext(ctx, markAllReadQuery(p.visibleFrom()), now)
	if err != nil {
		return 0, fmt.Errorf("mark all notifications read: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("mark all notifications read: %w", err)
	}
	return int(n), nil
}

// repeats counts, for each record, the events merged into it.
func (p *PostgresStore) repeats(ctx context.Context, records []Record) (map[string]int, error) {
	out := map[string]int{}
	if len(records) == 0 {
		return out, nil
	}
	ids := make([]string, len(records))
	for i, rec := range records {
		ids[i] = rec.Event.ID
	}
	rows, err := p.db.QueryContext(ctx, `SELECT merged_into, COUNT(*) FROM events
		WHERE tenant_id = `+pq.QuoteLiteral(p.tenant)+` AND merged_into = ANY($1) GROUP BY merged_into`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("count repeats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, fmt.Errorf("count repeats: %w", err)
		}
		out[id] = int(n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count repeats: %w", err)
	}
	return out, nil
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

// records runs a query that selects recordColumns.
func (p *PostgresStore) records(ctx context.Context, query string, args ...any) ([]Record, error) {
	rows, err := p.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var rec Record
		e, st := &rec.Event, &rec.State
		var repository, status, reason, model, rule, dedupKey, threadID, mergedInto, override sql.NullString
		var confidence sql.NullFloat64
		var read, archived, ack, resolved, snoozed, updated sql.NullTime
		if err := rows.Scan(&e.ID, &e.Source, &e.EventType, &repository, &e.AttentionClass,
			&status, &reason, &model, &confidence, &rule,
			&dedupKey, &threadID, &mergedInto, &e.CreatedAt,
			&read, &archived, &ack, &resolved, &snoozed, &override, &updated); err != nil {
			return nil, err
		}
		e.Repository = repository.String
		e.DedupKey, e.ThreadID, e.MergedInto = dedupKey.String, threadID.String, mergedInto.String
		if status.Valid || reason.Valid {
			e.DecisionState = &event.DecisionState{
				Status: status.String, Reason: reason.String, ModelVersion: model.String,
				MatchedRule: rule.String, Confidence: confidence.Float64,
			}
		}
		st.EventID = e.ID
		st.ReadAt, st.ArchivedAt = nullTime(read), nullTime(archived)
		st.AcknowledgedAt, st.ResolvedAt, st.SnoozedUntil = nullTime(ack), nullTime(resolved), nullTime(snoozed)
		st.PriorityOverride = Level(override.String)
		st.UpdatedAt = updated.Time
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate notifications: %w", err)
	}
	return out, nil
}

// VisibleFrom is the FROM and WHERE of every read over the visible notifications of tenant:
// events joined with their state, deleted notifications left out. Other packages build
// read-only aggregates on it, so they keep to the same tenant filter.
func VisibleFrom(tenant string) string { return visibleFrom(tenant) }

// LevelSQL is LevelOf in SQL, over the aliases e (events) and s (notification_state) of VisibleFrom.
const LevelSQL = levelExpr

// OutcomeSQL is OutcomeOf in SQL, over the aliases of VisibleFrom.
const OutcomeSQL = outcomeExpr

// Recent returns the newest limit visible notifications, archived and merged ones included,
// newest first. Repeat counts are not filled.
func (p *PostgresStore) Recent(ctx context.Context, limit int) ([]Item, error) {
	if limit < 1 {
		return []Item{}, nil
	}
	records, err := p.records(ctx, `SELECT `+recordColumns+p.visibleFrom()+` ORDER BY `+newestOrder+` LIMIT $1`, int64(limit))
	if err != nil {
		return nil, fmt.Errorf("read recent notifications: %w", err)
	}
	return items(records, nil), nil
}

// ByIDs returns the visible notifications among ids, newest first. An unknown, deleted or
// other tenant's id is left out. Repeat counts are not filled.
func (p *PostgresStore) ByIDs(ctx context.Context, ids []string) ([]Item, error) {
	keep := make([]string, 0, len(ids))
	for _, id := range ids {
		if event.Storable(id) {
			keep = append(keep, id)
		}
	}
	if len(keep) == 0 {
		return []Item{}, nil
	}
	records, err := p.records(ctx, `SELECT `+recordColumns+p.visibleFrom()+` AND e.id = ANY($1) ORDER BY `+newestOrder, pq.Array(keep))
	if err != nil {
		return nil, fmt.Errorf("read notifications by id: %w", err)
	}
	return items(records, nil), nil
}
