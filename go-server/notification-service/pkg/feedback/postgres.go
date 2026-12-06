package feedback

import (
	"context"
	"database/sql"
	"fmt"
)

// DB is the part of *sql.DB the PostgreSQL store needs.
type DB interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// PostgresStore keeps feedback in the feedback table (see pkg/db).
type PostgresStore struct{ db DB }

// NewPostgresStore wraps a database handle.
func NewPostgresStore(db DB) *PostgresStore { return &PostgresStore{db: db} }

// Add implements Store.
func (p *PostgresStore) Add(ctx context.Context, f EventFeedback) error {
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO feedback (id, event_id, user_id, action, scope, reason, override_id, source, event_type, repository, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		f.ID, f.EventID, f.UserID, f.Action, f.Scope, f.Reason, f.OverrideID, f.Source, f.EventType, f.Repository, f.CreatedAt)
	return err
}

// List implements Store.
func (p *PostgresStore) List(ctx context.Context, f Filter) ([]EventFeedback, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 10_000
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, event_id, user_id, action, scope, reason, override_id, source, event_type, repository, created_at
		FROM feedback
		WHERE tenant_id = 'default' AND ($1 = '' OR event_id = $1) AND ($2 = '' OR user_id = $2) AND created_at >= $3
		ORDER BY created_at DESC LIMIT $4`, f.EventID, f.UserID, f.Since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventFeedback
	for rows.Next() {
		var x EventFeedback
		if err := rows.Scan(&x.ID, &x.EventID, &x.UserID, &x.Action, &x.Scope, &x.Reason, &x.OverrideID, &x.Source, &x.EventType, &x.Repository, &x.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// AddTenant implements TenantStore. A row whose id already exists is left alone and reported
// as not added.
func (p *PostgresStore) AddTenant(ctx context.Context, tenantID string, f EventFeedback) (bool, error) {
	return addTenant(ctx, p.db, tenantID, f)
}

// AddTenantTx is AddTenant inside the caller's transaction, so a signal and another write commit
// or roll back together. The SQL stays here with the rest of the feedback table.
func (p *PostgresStore) AddTenantTx(ctx context.Context, tx Execer, tenantID string, f EventFeedback) (bool, error) {
	return addTenant(ctx, tx, tenantID, f)
}

// Execer is the part of a database handle or transaction that runs one statement.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func addTenant(ctx context.Context, db Execer, tenantID string, f EventFeedback) (bool, error) {
	res, err := db.ExecContext(ctx, `
		INSERT INTO feedback (id, event_id, user_id, action, scope, reason, override_id, source, event_type, repository, created_at, tenant_id, snooze_duration, task_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (id) DO NOTHING`,
		f.ID, f.EventID, f.UserID, f.Action, f.Scope, f.Reason, f.OverrideID, f.Source, f.EventType, f.Repository, f.CreatedAt, tenantID, f.SnoozeDuration, f.TaskID)
	if err != nil {
		return false, fmt.Errorf("insert tenant feedback: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count inserted tenant feedback: %w", err)
	}
	return n > 0, nil
}

// ListTenant implements TenantStore. Rows are newest first, ties broken by id.
func (p *PostgresStore) ListTenant(ctx context.Context, tenantID string, f Filter) ([]EventFeedback, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 10_000
	}
	rows, err := p.db.QueryContext(ctx, `
		SELECT id, event_id, user_id, action, scope, reason, override_id, source, event_type, repository, created_at, snooze_duration, task_id
		FROM feedback
		WHERE tenant_id = $1 AND ($2 = '' OR event_id = $2) AND ($3 = '' OR user_id = $3) AND created_at >= $4
		ORDER BY created_at DESC, id DESC LIMIT $5`, tenantID, f.EventID, f.UserID, f.Since, limit)
	if err != nil {
		return nil, fmt.Errorf("list tenant feedback: %w", err)
	}
	defer rows.Close()
	var out []EventFeedback
	for rows.Next() {
		var x EventFeedback
		if err := rows.Scan(&x.ID, &x.EventID, &x.UserID, &x.Action, &x.Scope, &x.Reason, &x.OverrideID, &x.Source, &x.EventType, &x.Repository, &x.CreatedAt, &x.SnoozeDuration, &x.TaskID); err != nil {
			return nil, fmt.Errorf("scan tenant feedback: %w", err)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
