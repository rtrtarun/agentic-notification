package contacts

import (
	"context"
	"database/sql"
	"errors"
)

// DB is the part of *sql.DB the PostgreSQL store needs.
type DB interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// PostgresStore keeps contacts in the contacts table (see pkg/db).
type PostgresStore struct{ db DB }

// NewPostgresStore returns a store over db.
func NewPostgresStore(db DB) *PostgresStore { return &PostgresStore{db: db} }

// Put replaces the person's contact. An identical contact is left untouched, so a retried
// call does not even change updated_at.
func (p *PostgresStore) Put(ctx context.Context, tenantID, userID string, c Contact) error {
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO contacts (tenant_id, user_id, email, slack_user_id, phone, updated_at)
		VALUES ($1, $2, $3, $4, $5, NOW())
		ON CONFLICT (tenant_id, user_id) DO UPDATE
		SET email = EXCLUDED.email, slack_user_id = EXCLUDED.slack_user_id,
		    phone = EXCLUDED.phone, updated_at = NOW()
		WHERE (contacts.email, contacts.slack_user_id, contacts.phone)
		      IS DISTINCT FROM (EXCLUDED.email, EXCLUDED.slack_user_id, EXCLUDED.phone)`,
		tenantID, userID, c.Email, c.SlackUserID, c.Phone)
	return err
}

// Get returns the person's contact, or ErrNotFound.
func (p *PostgresStore) Get(ctx context.Context, tenantID, userID string) (Contact, error) {
	var c Contact
	err := p.db.QueryRowContext(ctx, `
		SELECT email, slack_user_id, phone, updated_at FROM contacts
		WHERE tenant_id = $1 AND user_id = $2`, tenantID, userID).
		Scan(&c.Email, &c.SlackUserID, &c.Phone, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Contact{}, ErrNotFound
	}
	return c, err
}

// Delete removes the person's contact.
func (p *PostgresStore) Delete(ctx context.Context, tenantID, userID string) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM contacts WHERE tenant_id = $1 AND user_id = $2`, tenantID, userID)
	return err
}
