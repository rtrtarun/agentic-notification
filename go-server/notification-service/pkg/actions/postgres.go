package actions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

// PostgresStore marks tokens used in the action_tokens_used table (see pkg/db). The job and the
// signal are written by the delivery and feedback stores, whose SQL stays in their packages, on
// the same transaction.
type PostgresStore struct {
	db    *sql.DB
	queue *delivery.PostgresStore
	fb    *feedback.PostgresStore
}

// NewPostgresStore returns a store over db.
func NewPostgresStore(db *sql.DB) *PostgresStore {
	return &PostgresStore{db: db, queue: delivery.NewPostgresStore(db), fb: feedback.NewPostgresStore(db)}
}

// Redeem implements Store. It inserts the mark with ON CONFLICT DO NOTHING; when no row was
// inserted the token is a replay and nothing else is written. Otherwise the job and the signal
// are written and everything commits together, or rolls back together.
func (p *PostgresStore) Redeem(ctx context.Context, use Use, job delivery.Job, fb feedback.EventFeedback) (bool, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin action transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO action_tokens_used (token_hash, tenant_id) VALUES ($1, $2)
		ON CONFLICT (token_hash) DO NOTHING`, use.TokenHash, use.TenantID)
	if err != nil {
		return false, fmt.Errorf("mark action token used: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count marked action token: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	if _, err := p.queue.EnqueueTx(ctx, tx, job); err != nil {
		return false, fmt.Errorf("enqueue callback: %w", err)
	}
	if _, err := p.fb.AddTenantTx(ctx, tx, use.TenantID, fb); err != nil {
		return false, fmt.Errorf("record action feedback: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit action transaction: %w", err)
	}
	return true, nil
}

// Used implements Store.
func (p *PostgresStore) Used(ctx context.Context, tenantID, tokenHash string) (bool, error) {
	var one int
	err := p.db.QueryRowContext(ctx, `SELECT 1 FROM action_tokens_used WHERE token_hash = $1 AND tenant_id = $2`, tokenHash, tenantID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read action token: %w", err)
	}
	return true, nil
}
