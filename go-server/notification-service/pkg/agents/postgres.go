package agents

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// DB is the part of *sql.DB the PostgreSQL store needs.
type DB interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// PostgresStore keeps registrations in the agents table (see pkg/db).
type PostgresStore struct{ db DB }

// NewPostgresStore wraps a database handle.
func NewPostgresStore(db DB) *PostgresStore { return &PostgresStore{db: db} }

const agentColumns = `name, display_name, owner, team, description, status, created_by, created_at, updated_at`

// upsertQuery is one statement, so two writers cannot lose a field of each other. A NULL argument
// keeps the stored value. xmax is 0 only in a row that this statement inserted.
const upsertQuery = `INSERT INTO agents (tenant_id, name, display_name, owner, team, description, status, created_by, created_at, updated_at)
	VALUES ($1, $2, COALESCE($3::text, ''), COALESCE($4::text, ''), COALESCE($5::text, ''), COALESCE($6::text, ''), COALESCE($7::text, 'active'), $8, $9, $9)
	ON CONFLICT (tenant_id, name) DO UPDATE SET
		display_name = COALESCE($3::text, agents.display_name),
		owner = COALESCE($4::text, agents.owner),
		team = COALESCE($5::text, agents.team),
		description = COALESCE($6::text, agents.description),
		status = COALESCE($7::text, agents.status),
		updated_at = EXCLUDED.updated_at
	RETURNING ` + agentColumns + `, (xmax = 0)`

func scanAgent(scan func(...any) error, extra ...any) (Agent, error) {
	var a Agent
	err := scan(append([]any{&a.Name, &a.DisplayName, &a.Owner, &a.Team, &a.Description, &a.Status, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt}, extra...)...)
	a.CreatedAt, a.UpdatedAt = a.CreatedAt.UTC(), a.UpdatedAt.UTC()
	return a, err
}

// List implements Store.
func (p *PostgresStore) List(ctx context.Context, tenantID string) ([]Agent, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+agentColumns+` FROM agents WHERE tenant_id = $1 ORDER BY name COLLATE "C"`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	defer rows.Close()
	var out []Agent
	for rows.Next() {
		a, err := scanAgent(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("list agents: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	return out, nil
}

// Get implements Store.
func (p *PostgresStore) Get(ctx context.Context, tenantID, name string) (Agent, error) {
	a, err := scanAgent(p.db.QueryRowContext(ctx, `SELECT `+agentColumns+` FROM agents WHERE tenant_id = $1 AND name = $2`, tenantID, name).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	if err != nil {
		return Agent{}, fmt.Errorf("get agent: %w", err)
	}
	return a, nil
}

// Upsert implements Store.
func (p *PostgresStore) Upsert(ctx context.Context, tenantID, name string, c Changes, actor string, at time.Time) (Agent, bool, error) {
	var created bool
	row := p.db.QueryRowContext(ctx, upsertQuery, tenantID, name, c.DisplayName, c.Owner, c.Team, c.Description, c.Status, actor, at.UTC().Truncate(time.Microsecond))
	a, err := scanAgent(row.Scan, &created)
	if err != nil {
		return Agent{}, false, fmt.Errorf("upsert agent: %w", err)
	}
	return a, created, nil
}

// Delete implements Store.
func (p *PostgresStore) Delete(ctx context.Context, tenantID, name string) error {
	res, err := p.db.ExecContext(ctx, `DELETE FROM agents WHERE tenant_id = $1 AND name = $2`, tenantID, name)
	if err != nil {
		return fmt.Errorf("delete agent: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete agent: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
