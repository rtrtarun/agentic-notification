package callbacks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// DB is the part of *sql.DB the PostgreSQL store needs.
type DB interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// PostgresStore keeps callback URLs in the tenant_callbacks table (see pkg/db).
type PostgresStore struct{ db DB }

// NewPostgresStore returns a store over db.
func NewPostgresStore(db DB) *PostgresStore { return &PostgresStore{db: db} }

// Put sets the tenant's URL. The same URL is left untouched, so updated_at does not move.
func (p *PostgresStore) Put(ctx context.Context, tenantID, rawURL string) error {
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO tenant_callbacks (tenant_id, url, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT (tenant_id) DO UPDATE SET url = EXCLUDED.url, updated_at = NOW()
		WHERE tenant_callbacks.url IS DISTINCT FROM EXCLUDED.url`, tenantID, rawURL)
	if err != nil {
		return fmt.Errorf("upsert tenant callback: %w", err)
	}
	return nil
}

// Get returns the tenant's callback, or ErrNotFound.
func (p *PostgresStore) Get(ctx context.Context, tenantID string) (Callback, error) {
	var c Callback
	err := p.db.QueryRowContext(ctx, `SELECT url, updated_at FROM tenant_callbacks WHERE tenant_id = $1`, tenantID).
		Scan(&c.URL, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Callback{}, ErrNotFound
	}
	if err != nil {
		return Callback{}, fmt.Errorf("read tenant callback: %w", err)
	}
	return c, nil
}

// Delete removes the tenant's callback.
func (p *PostgresStore) Delete(ctx context.Context, tenantID string) error {
	if _, err := p.db.ExecContext(ctx, `DELETE FROM tenant_callbacks WHERE tenant_id = $1`, tenantID); err != nil {
		return fmt.Errorf("delete tenant callback: %w", err)
	}
	return nil
}
