package attention

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// scheduleTenant is the tenant of every row that this store reads or writes: the console workspace.
// Each statement binds it as a parameter and filters on it, so a row of another tenant is never
// read, claimed or changed here. Phase 47f adds the app tenants.
const scheduleTenant = "default"

// PostgresScheduleStore keeps the personal digest schedule in the digest_schedules table (see
// pkg/db). Every statement filters tenant_id on scheduleTenant.
type PostgresScheduleStore struct{ db DB }

// NewPostgresScheduleStore wraps a database handle.
func NewPostgresScheduleStore(db DB) *PostgresScheduleStore { return &PostgresScheduleStore{db: db} }

// Put implements ScheduleStore.
func (p *PostgresScheduleStore) Put(ctx context.Context, userID string, nextDue time.Time) error {
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO digest_schedules (tenant_id, user_id, next_due_at) VALUES ($3, $1, $2)
		ON CONFLICT (tenant_id, user_id) DO UPDATE SET next_due_at = EXCLUDED.next_due_at, attempts = 0, updated_at = NOW()`,
		userID, nextDue, scheduleTenant)
	if err != nil {
		return fmt.Errorf("save digest schedule: %w", err)
	}
	return nil
}

// Delete implements ScheduleStore.
func (p *PostgresScheduleStore) Delete(ctx context.Context, userID string) error {
	if _, err := p.db.ExecContext(ctx, `DELETE FROM digest_schedules WHERE tenant_id = $2 AND user_id = $1`, userID, scheduleTenant); err != nil {
		return fmt.Errorf("delete digest schedule: %w", err)
	}
	return nil
}

// Get implements ScheduleStore.
func (p *PostgresScheduleStore) Get(ctx context.Context, userID string) (ScheduleEntry, bool, error) {
	var (
		e    ScheduleEntry
		last sql.NullTime
	)
	err := p.db.QueryRowContext(ctx, `
		SELECT user_id, next_due_at, last_digest_at, attempts FROM digest_schedules
		WHERE tenant_id = $2 AND user_id = $1`, userID, scheduleTenant).Scan(&e.UserID, &e.NextDueAt, &last, &e.Attempts)
	if err == sql.ErrNoRows {
		return ScheduleEntry{}, false, nil
	}
	if err != nil {
		return ScheduleEntry{}, false, fmt.Errorf("read digest schedule: %w", err)
	}
	e.LastDigestAt = last.Time
	return e, true, nil
}

// Claim implements ScheduleStore. The inner select locks the due rows with SKIP LOCKED, so
// replicas that claim at the same time get different rows.
func (p *PostgresScheduleStore) Claim(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]ScheduleEntry, error) {
	rows, err := p.db.QueryContext(ctx, `
		UPDATE digest_schedules SET lease_until = $2
		WHERE tenant_id = $4 AND user_id IN (
			SELECT user_id FROM digest_schedules
			WHERE tenant_id = $4 AND next_due_at <= $1 AND (lease_until IS NULL OR lease_until <= $1)
			ORDER BY next_due_at LIMIT $3
			FOR UPDATE SKIP LOCKED)
		RETURNING user_id, next_due_at, last_digest_at, attempts`, now, now.Add(lease), limit, scheduleTenant)
	if err != nil {
		return nil, fmt.Errorf("claim digest schedules: %w", err)
	}
	defer rows.Close()
	var out []ScheduleEntry
	for rows.Next() {
		var (
			e    ScheduleEntry
			last sql.NullTime
		)
		if err := rows.Scan(&e.UserID, &e.NextDueAt, &last, &e.Attempts); err != nil {
			return nil, fmt.Errorf("read claimed digest schedule: %w", err)
		}
		e.LastDigestAt = last.Time
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read claimed digest schedules: %w", err)
	}
	sortByDue(out)
	return out, nil
}

// Complete implements ScheduleStore.
func (p *PostgresScheduleStore) Complete(ctx context.Context, userID string, next, digestAt time.Time) error {
	var last any
	if !digestAt.IsZero() {
		last = digestAt
	}
	_, err := p.db.ExecContext(ctx, `
		UPDATE digest_schedules SET next_due_at = $2, lease_until = NULL, attempts = 0,
			last_digest_at = COALESCE($3, last_digest_at), updated_at = NOW()
		WHERE tenant_id = $4 AND user_id = $1`, userID, next, last, scheduleTenant)
	if err != nil {
		return fmt.Errorf("complete digest schedule: %w", err)
	}
	return nil
}

// Retry implements ScheduleStore.
func (p *PostgresScheduleStore) Retry(ctx context.Context, userID string, at time.Time) error {
	_, err := p.db.ExecContext(ctx, `
		UPDATE digest_schedules SET next_due_at = $2, lease_until = NULL, attempts = attempts + 1, updated_at = NOW()
		WHERE tenant_id = $3 AND user_id = $1`, userID, at, scheduleTenant)
	if err != nil {
		return fmt.Errorf("retry digest schedule: %w", err)
	}
	return nil
}
