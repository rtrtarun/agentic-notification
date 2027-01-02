package event

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// getManyChunk bounds the ids of one GetMany statement.
const getManyChunk = 1000

type SQLExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type PostgresRepository struct {
	queryer SQLExecutor
	// tenant is the workspace that the console reads (List, Get, GetMany, Page and the
	// ReportReader) see. NewPostgresRepository sets DefaultTenant.
	tenant string
	// beforeReserveCommit is a test hook that runs in Reserve after the INSERT and before the
	// commit. It is nil in the service.
	beforeReserveCommit func(tx *sql.Tx)
}

func NewPostgresRepository(queryer SQLExecutor) *PostgresRepository {
	return &PostgresRepository{queryer: queryer, tenant: DefaultTenant}
}

// ForTenant returns a repository on the same database whose console reads see only the events
// of workspace tenantID. tenantID is DefaultTenant or a hosted tenant id (IsHostedTenant).
func (r *PostgresRepository) ForTenant(tenantID string) (*PostgresRepository, error) {
	if err := checkWorkspaceTenant(tenantID); err != nil {
		return nil, err
	}
	return &PostgresRepository{queryer: r.queryer, tenant: tenantID}, nil
}

// inTenant is the SQL condition that keeps a console read to the repository's workspace. The
// tenant is DefaultTenant or a checked hosted id, and QuoteLiteral escapes it.
func (r *PostgresRepository) inTenant() string {
	return `tenant_id = ` + pq.QuoteLiteral(r.tenant)
}

// Save stores the event once; a repeated id changes nothing, except that a reservation whose
// lease passed (a crashed critical send) is replaced.
func (r *PostgresRepository) Save(ctx context.Context, evt Event) error {
	args, err := eventArgs(evt)
	if err != nil {
		return err
	}
	_, err = r.queryer.ExecContext(ctx, `INSERT INTO events (`+insertColumns+`)
		VALUES (`+insertValues+`)`+takeOverStale, args...)
	return err
}

// insertColumns and insertValues write one event; their arguments are eventArgs, in this order.
const (
	insertColumns = `id, source, event_type, repository,
		attention_class, decision_status, decision_reason,
		decision_model_version, decision_confidence, decision_matched_rule,
		payload, dedup_key, thread_id, merged_into, attention_state,
		trace_id, parent_event_id, agent_name,
		tenant_id, recipient_id, idempotency_key, in_app, title, body, created_at`
	insertValues = `$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, COALESCE($25, NOW())`
)

// takeOverStale replaces an existing row only when it is a reservation whose lease has passed.
// The database clock decides, so every replica agrees.
const takeOverStale = `
	ON CONFLICT (id) DO UPDATE SET
		source = EXCLUDED.source, event_type = EXCLUDED.event_type, repository = EXCLUDED.repository,
		attention_class = EXCLUDED.attention_class, decision_status = EXCLUDED.decision_status,
		decision_reason = EXCLUDED.decision_reason, decision_model_version = EXCLUDED.decision_model_version,
		decision_confidence = EXCLUDED.decision_confidence, decision_matched_rule = EXCLUDED.decision_matched_rule,
		payload = EXCLUDED.payload, dedup_key = EXCLUDED.dedup_key, thread_id = EXCLUDED.thread_id,
		merged_into = EXCLUDED.merged_into, attention_state = EXCLUDED.attention_state,
		trace_id = EXCLUDED.trace_id, parent_event_id = EXCLUDED.parent_event_id, agent_name = EXCLUDED.agent_name,
		tenant_id = EXCLUDED.tenant_id, recipient_id = EXCLUDED.recipient_id,
		idempotency_key = EXCLUDED.idempotency_key, in_app = EXCLUDED.in_app, title = EXCLUDED.title,
		body = EXCLUDED.body, created_at = EXCLUDED.created_at, reserved_until = EXCLUDED.reserved_until
	WHERE events.decision_status = 'sending' AND (events.reserved_until IS NULL OR events.reserved_until < NOW())`

// eventArgs are the column values of evt, in insertColumns' order.
func eventArgs(evt Event) ([]any, error) {
	payload, err := json.Marshal(evt.Payload)
	if err != nil {
		return nil, fmt.Errorf("marshal payload: %w", err)
	}

	var decisionStatus, decisionReason, decisionModelVersion, decisionMatchedRule sql.NullString
	var decisionConfidence sql.NullFloat64

	if evt.DecisionState != nil {
		decisionStatus = sql.NullString{String: evt.DecisionState.Status, Valid: evt.DecisionState.Status != ""}
		decisionReason = sql.NullString{String: evt.DecisionState.Reason, Valid: evt.DecisionState.Reason != ""}
		decisionModelVersion = sql.NullString{String: evt.DecisionState.ModelVersion, Valid: evt.DecisionState.ModelVersion != ""}
		decisionMatchedRule = sql.NullString{String: evt.DecisionState.MatchedRule, Valid: evt.DecisionState.MatchedRule != ""}
		if evt.DecisionState.Confidence > 0 {
			decisionConfidence = sql.NullFloat64{Float64: evt.DecisionState.Confidence, Valid: true}
		}
	}

	attentionClass := evt.AttentionClass
	if attentionClass == "" {
		attentionClass = AttentionStandard
	}
	tenantID := evt.TenantID
	if tenantID == "" {
		tenantID = DefaultTenant
	}
	workState := AttentionStateDone
	if evt.AttentionPending {
		workState = AttentionStatePending
	}

	return []any{
		evt.ID,
		evt.Source,
		evt.EventType,
		evt.Repository,
		attentionClass,
		decisionStatus,
		decisionReason,
		decisionModelVersion,
		decisionConfidence,
		decisionMatchedRule,
		string(payload),
		nullString(evt.DedupKey),
		nullString(evt.ThreadID),
		nullString(evt.MergedInto),
		workState,
		nullString(evt.TraceID),
		nullString(evt.ParentEventID),
		nullString(evt.AgentName),
		tenantID,
		nullString(evt.RecipientID),
		nullString(evt.IdempotencyKey),
		evt.InApp,
		evt.Title,
		evt.Body,
		createdAtArg(evt.CreatedAt),
	}, nil
}

// eventColumns is the column list every query that returns events uses, in scanEvent's order.
const eventColumns = `id, source, event_type, repository,
	attention_class, decision_status, decision_reason,
	decision_model_version, decision_confidence, decision_matched_rule,
	payload, dedup_key, thread_id, merged_into, created_at, trace_id, parent_event_id, agent_name`

func (r *PostgresRepository) List(ctx context.Context) ([]Event, error) {
	rows, err := r.queryer.QueryContext(ctx, `SELECT `+eventColumns+` FROM events WHERE `+r.inTenant()+` ORDER BY created_at DESC, id DESC LIMIT $1`, DefaultListLimit)
	if err != nil {
		return nil, err
	}
	results, err := scanEvents(rows)
	if err != nil {
		return nil, err
	}
	// The query returns newest first so LIMIT keeps the most recent rows. Ties in created_at are
	// broken by id, so the order (and the traces built from it) is the same every time and the
	// same as the Java service's.
	for i, j := 0, len(results)-1; i < j; i, j = i+1, j-1 {
		results[i], results[j] = results[j], results[i]
	}
	return results, nil
}

// Get implements Repository.
func (r *PostgresRepository) Get(ctx context.Context, id string) (Event, error) {
	if !Storable(id) {
		return Event{}, ErrNotFound
	}
	rows, err := r.queryer.QueryContext(ctx, `SELECT `+eventColumns+` FROM events WHERE `+r.inTenant()+` AND id = $1`, id)
	if err != nil {
		return Event{}, fmt.Errorf("get event: %w", err)
	}
	evt, ok, err := firstEvent(rows)
	if err != nil {
		return Event{}, fmt.Errorf("get event: %w", err)
	}
	if !ok {
		return Event{}, ErrNotFound
	}
	return evt, nil
}

// GetMany implements Repository, with at most getManyChunk ids in one statement.
func (r *PostgresRepository) GetMany(ctx context.Context, ids []string) ([]Event, error) {
	wanted := uniqueStorable(ids)
	var out []Event
	for len(wanted) > 0 {
		n := min(len(wanted), getManyChunk)
		rows, err := r.queryer.QueryContext(ctx,
			`SELECT `+eventColumns+` FROM events WHERE `+r.inTenant()+` AND id = ANY($1)`, pq.Array(wanted[:n]))
		if err != nil {
			return nil, fmt.Errorf("get events: %w", err)
		}
		list, err := scanEvents(rows)
		if err != nil {
			return nil, fmt.Errorf("get events: %w", err)
		}
		out = append(out, list...)
		wanted = wanted[n:]
	}
	return out, nil
}

// Page implements Repository. The order and the keyset predicate are served by
// events_tenant_created_id_idx; ids compare byte-wise, whatever the database's collation.
func (r *PostgresRepository) Page(ctx context.Context, q PageQuery) ([]Event, bool, error) {
	limit := pageLimit(q.Limit)
	if limit == 0 || !Storable(q.TraceID) {
		return nil, false, nil
	}
	query, args := pageStatement(r.inTenant(), q, limit)
	rows, err := r.queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("page events: %w", err)
	}
	out, err := scanEvents(rows)
	if err != nil {
		return nil, false, fmt.Errorf("page events: %w", err)
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// pageStatement builds the query of one page. It asks for one row more than limit, which is how
// Page knows whether older events remain.
func pageStatement(inTenant string, q PageQuery, limit int) (string, []any) {
	query := `SELECT ` + eventColumns + ` FROM events WHERE ` + inTenant
	var args []any
	if q.TraceID != "" {
		args = append(args, q.TraceID)
		query += fmt.Sprintf(` AND trace_id = $%d`, len(args))
	}
	if q.Before != nil {
		at, id, op := q.Before.Bound()
		args = append(args, at, id)
		query += fmt.Sprintf(` AND (created_at, id COLLATE "C") %s ($%d::timestamptz, $%d::text)`, op, len(args)-1, len(args))
	}
	args = append(args, int64(limit)+1)
	query += fmt.Sprintf(` ORDER BY created_at DESC, id COLLATE "C" DESC LIMIT $%d`, len(args))
	return query, args
}

// scanEvents reads every row and closes them.
func scanEvents(rows *sql.Rows) ([]Event, error) {
	return scanEventsWith(rows, nil)
}

// scanEventsWith is scanEvents for a query that selects more columns after eventColumns: extra
// returns the scan targets of those columns for one event.
func scanEventsWith(rows *sql.Rows, extra func(*Event) []any) ([]Event, error) {
	defer rows.Close()
	var results []Event
	for rows.Next() {
		var evt Event
		var payload string
		var decisionStatus, decisionReason, decisionModelVersion, decisionMatchedRule sql.NullString
		var decisionConfidence sql.NullFloat64
		var repository, dedupKey, threadID, mergedInto, traceID, parentEventID, agentName sql.NullString

		dest := []any{
			&evt.ID, &evt.Source, &evt.EventType, &repository,
			&evt.AttentionClass, &decisionStatus, &decisionReason,
			&decisionModelVersion, &decisionConfidence, &decisionMatchedRule,
			&payload, &dedupKey, &threadID, &mergedInto, &evt.CreatedAt, &traceID, &parentEventID, &agentName,
		}
		if extra != nil {
			dest = append(dest, extra(&evt)...)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}

		if err := json.Unmarshal([]byte(payload), &evt.Payload); err != nil {
			return nil, err
		}

		evt.Repository = repository.String
		evt.DedupKey, evt.ThreadID, evt.MergedInto = dedupKey.String, threadID.String, mergedInto.String
		evt.TraceID, evt.ParentEventID, evt.AgentName = traceID.String, parentEventID.String, agentName.String

		if decisionStatus.Valid || decisionReason.Valid {
			evt.DecisionState = &DecisionState{
				Status:       decisionStatus.String,
				Reason:       decisionReason.String,
				ModelVersion: decisionModelVersion.String,
				MatchedRule:  decisionMatchedRule.String,
			}
			if decisionConfidence.Valid {
				evt.DecisionState.Confidence = decisionConfidence.Float64
			}
		}

		results = append(results, evt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate events: %w", err)
	}
	return results, nil
}

// ClaimPending implements WorkQueue. FOR UPDATE SKIP LOCKED lets several workers
// share the queue without ever claiming the same event, and the class filter keeps
// critical events out of it whatever their stored state.
func (r *PostgresRepository) ClaimPending(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]Event, error) {
	rows, err := r.queryer.QueryContext(ctx, `
		UPDATE events SET attention_state = 'processing', attention_lease_until = $2, attention_attempts = attention_attempts + 1
		WHERE id IN (
			SELECT id FROM events
			WHERE tenant_id = 'default'
			  AND attention_class IN ('standard', 'background')
			  AND decision_status = 'queued'
			  AND (attention_state = 'pending' OR (attention_state = 'processing' AND attention_lease_until <= $1))
			ORDER BY created_at LIMIT $3 FOR UPDATE SKIP LOCKED)
		RETURNING `+eventColumns, now, now.Add(lease), limit)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

// ListDelayed implements WorkQueue.
func (r *PostgresRepository) ListDelayed(ctx context.Context, limit int) ([]Event, error) {
	rows, err := r.queryer.QueryContext(ctx, `
		SELECT `+eventColumns+` FROM events
		WHERE tenant_id = 'default' AND decision_status = 'delayed' AND attention_class <> 'critical'
		ORDER BY created_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

// UpdateDecision implements WorkQueue. The WHERE clause is the last line of
// defence: a critical row is never updated, whatever the caller asked.
func (r *PostgresRepository) UpdateDecision(ctx context.Context, id, class string, state DecisionState) error {
	if class == AttentionCritical {
		return ErrCriticalImmutable
	}
	res, err := r.queryer.ExecContext(ctx, `
		UPDATE events SET attention_class = $2, decision_status = $3, decision_reason = $4,
			decision_model_version = $5, decision_confidence = $6,
			attention_state = 'done', attention_lease_until = NULL
		WHERE id = $1 AND attention_class <> 'critical'`,
		id, class, nullString(state.Status), nullString(state.Reason), nullString(state.ModelVersion),
		sql.NullFloat64{Float64: state.Confidence, Valid: state.Confidence > 0})
	if err != nil {
		return err
	}
	if res == nil {
		return nil
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		// Either the event is gone (retention) or it is critical; a critical event must say so.
		return r.criticalOrMissing(ctx, id)
	}
	return nil
}

func (r *PostgresRepository) criticalOrMissing(ctx context.Context, id string) error {
	rows, err := r.queryer.QueryContext(ctx, `SELECT 1 FROM events WHERE id = $1 AND attention_class = 'critical'`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return ErrCriticalImmutable
	}
	return rows.Err()
}

// Exists reports whether an event with this ID is already stored.
func (r *PostgresRepository) Exists(ctx context.Context, id string) (bool, error) {
	rows, err := r.queryer.QueryContext(ctx, `SELECT 1 FROM events WHERE id = $1`, id)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	found := rows.Next()
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("check event exists: %w", err)
	}
	return found, nil
}

// DeleteOlderThan removes events created before cutoff and returns how many.
func (r *PostgresRepository) DeleteOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := r.queryer.ExecContext(ctx, `DELETE FROM events WHERE created_at < $1`, cutoff)
	if err != nil {
		return 0, err
	}
	if res == nil {
		return 0, nil
	}
	return res.RowsAffected()
}

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

// TenantDecision implements TenantDecisionReader. The tenant is part of the WHERE clause.
func (r *PostgresRepository) TenantDecision(ctx context.Context, tenantID, id string) (TenantDecision, bool, error) {
	rows, err := r.queryer.QueryContext(ctx,
		`SELECT attention_class, COALESCE(decision_status, '') FROM events WHERE id = $1 AND tenant_id = $2`, id, tenantID)
	if err != nil {
		return TenantDecision{}, false, fmt.Errorf("read tenant event decision: %w", err)
	}
	defer rows.Close()
	var d TenantDecision
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return TenantDecision{}, false, fmt.Errorf("read tenant event decision: %w", err)
		}
		return TenantDecision{}, false, nil
	}
	if err := rows.Scan(&d.AttentionClass, &d.Status); err != nil {
		return TenantDecision{}, false, fmt.Errorf("scan tenant event decision: %w", err)
	}
	return d, true, nil
}

// createdAtArg is the created_at to write: the given time truncated to microseconds (see
// storedTime), or NULL so the database stamps the row with NOW() when none was given.
func createdAtArg(t time.Time) sql.NullTime {
	if t.IsZero() {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: storedTime(t), Valid: true}
}
