package schedule

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// PostgresStore keeps the leases in the schedule_leases table. The Java service uses the same table.
// Each acquire is one statement. Thus it operates through a connection pooler. No transaction stays
// open during the job.
type PostgresStore struct{ db *sql.DB }

// NewPostgresStore returns a store on db.
func NewPostgresStore(db *sql.DB) *PostgresStore { return &PostgresStore{db: db} }

// Acquire implements Store with the database's clock.
func (p *PostgresStore) Acquire(ctx context.Context, name, holder string, ttl, minGap time.Duration) (bool, error) {
	var got string
	err := p.db.QueryRowContext(ctx, `
		INSERT INTO schedule_leases (name, holder, lease_until, last_run_at, updated_at)
		VALUES ($1, $2, NOW() + make_interval(secs => $3), NOW(), NOW())
		ON CONFLICT (name) DO UPDATE SET holder = EXCLUDED.holder, lease_until = EXCLUDED.lease_until,
			last_run_at = EXCLUDED.last_run_at, updated_at = EXCLUDED.updated_at
		WHERE schedule_leases.lease_until <= NOW() AND schedule_leases.last_run_at <= NOW() - make_interval(secs => $4)
		RETURNING name`, name, holder, ttl.Seconds(), minGap.Seconds()).Scan(&got)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("acquire schedule lease %s: %w", name, err)
	}
	return true, nil
}

// Release implements Store.
func (p *PostgresStore) Release(ctx context.Context, name, holder string) error {
	if _, err := p.db.ExecContext(ctx, `UPDATE schedule_leases SET holder = '', lease_until = NOW(), updated_at = NOW()
		WHERE name = $1 AND holder = $2`, name, holder); err != nil {
		return fmt.Errorf("release schedule lease %s: %w", name, err)
	}
	return nil
}
