package orgs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// DB is the part of *sql.DB the PostgreSQL store needs.
type DB interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// PostgresStore keeps organisations in the orgs, tenants and api_keys tables (see pkg/db).
type PostgresStore struct{ db DB }

// NewPostgresStore wraps a database handle.
func NewPostgresStore(db DB) *PostgresStore { return &PostgresStore{db: db} }

const orgColumns = `id, name, status, plan, created_at`

const keyColumns = `id, org_id, name, prefix, tenant_id, created_by, created_at, last_used_at, revoked_at`

// CreateOrg implements Store. The organisation and its console tenant are one transaction.
func (p *PostgresStore) CreateOrg(ctx context.Context, org Org, console Tenant) (err error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = insertOrg(ctx, tx, org, console); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// insertOrg inserts an organisation and its console tenant in the transaction.
func insertOrg(ctx context.Context, tx *sql.Tx, org Org, console Tenant) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO orgs (id, name, status, plan, created_at) VALUES ($1,$2,$3,$4,$5)`,
		org.ID, org.Name, org.Status, org.Plan, org.CreatedAt); err != nil {
		return fmt.Errorf("insert organisation: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO tenants (id, org_id, external_id, kind, created_at) VALUES ($1,$2,$3,$4,$5)`,
		console.ID, console.OrgID, console.ExternalID, console.Kind, console.CreatedAt); err != nil {
		return fmt.Errorf("insert console tenant: %w", err)
	}
	return nil
}

// CreateOrgForMember implements Store. An advisory lock puts sign-ups in one line, so two
// sign-ups at the same time cannot both pass the limit.
func (p *PostgresStore) CreateOrgForMember(ctx context.Context, org Org, console Tenant, m Membership, limit int) (err error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, signupLock); err != nil {
		return fmt.Errorf("lock sign-up: %w", err)
	}
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM memberships`).Scan(&n); err != nil {
		return fmt.Errorf("count members: %w", err)
	}
	if n >= limit {
		err = ErrSignupFull
		return err
	}
	if err = insertOrg(ctx, tx, org, console); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO memberships (user_id, org_id, role, created_at) VALUES ($1,$2,$3,$4)`,
		m.UserID, m.OrgID, m.Role, m.CreatedAt); err != nil {
		return fmt.Errorf("insert membership: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// MembershipOf implements Store.
func (p *PostgresStore) MembershipOf(ctx context.Context, userID string) (Membership, error) {
	var m Membership
	err := p.db.QueryRowContext(ctx, `SELECT user_id, org_id, role, created_at FROM memberships WHERE user_id = $1`, userID).
		Scan(&m.UserID, &m.OrgID, &m.Role, &m.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Membership{}, ErrNotFound
	}
	if err != nil {
		return Membership{}, fmt.Errorf("get membership: %w", err)
	}
	return m, nil
}

// CountMembers implements Store.
func (p *PostgresStore) CountMembers(ctx context.Context) (int, error) {
	var n int
	if err := p.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM memberships`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count members: %w", err)
	}
	return n, nil
}

// GetOrg implements Store.
func (p *PostgresStore) GetOrg(ctx context.Context, id string) (Org, error) {
	var o Org
	err := p.db.QueryRowContext(ctx, `SELECT `+orgColumns+` FROM orgs WHERE id = $1`, id).
		Scan(&o.ID, &o.Name, &o.Status, &o.Plan, &o.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Org{}, ErrNotFound
	}
	if err != nil {
		return Org{}, fmt.Errorf("get organisation: %w", err)
	}
	return o, nil
}

// ListOrgs implements Store.
func (p *PostgresStore) ListOrgs(ctx context.Context) ([]Org, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+orgColumns+` FROM orgs ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, fmt.Errorf("list organisations: %w", err)
	}
	defer rows.Close()
	out := []Org{}
	for rows.Next() {
		var o Org
		if err := rows.Scan(&o.ID, &o.Name, &o.Status, &o.Plan, &o.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan organisation: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// UpdateOrg implements Store.
func (p *PostgresStore) UpdateOrg(ctx context.Context, id string, c Changes) (Org, error) {
	var o Org
	err := p.db.QueryRowContext(ctx, `
		UPDATE orgs SET name = COALESCE($2, name), status = COALESCE($3, status)
		WHERE id = $1 RETURNING `+orgColumns, id, c.Name, c.Status).
		Scan(&o.ID, &o.Name, &o.Status, &o.Plan, &o.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Org{}, ErrNotFound
	}
	if err != nil {
		return Org{}, fmt.Errorf("update organisation: %w", err)
	}
	return o, nil
}

// ConsoleTenant implements Store.
func (p *PostgresStore) ConsoleTenant(ctx context.Context, orgID string) (Tenant, error) {
	var t Tenant
	err := p.db.QueryRowContext(ctx, `
		SELECT id, org_id, external_id, kind, created_at FROM tenants
		WHERE org_id = $1 AND kind = $2 ORDER BY created_at LIMIT 1`, orgID, KindConsole).
		Scan(&t.ID, &t.OrgID, &t.ExternalID, &t.Kind, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Tenant{}, ErrNotFound
	}
	if err != nil {
		return Tenant{}, fmt.Errorf("get console tenant: %w", err)
	}
	return t, nil
}

// CreateKey implements Store.
func (p *PostgresStore) CreateKey(ctx context.Context, key APIKey, hash string) error {
	_, err := p.db.ExecContext(ctx, `
		INSERT INTO api_keys (id, org_id, name, prefix, key_hash, tenant_id, created_by, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		key.ID, key.OrgID, key.Name, key.Prefix, hash, key.TenantID, key.CreatedBy, key.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert key: %w", err)
	}
	return nil
}

// KeyByHash implements Store.
func (p *PostgresStore) KeyByHash(ctx context.Context, hash string) (APIKey, error) {
	k, err := scanKey(p.db.QueryRowContext(ctx, `SELECT `+keyColumns+` FROM api_keys WHERE key_hash = $1`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return APIKey{}, ErrNotFound
	}
	if err != nil {
		return APIKey{}, fmt.Errorf("get key: %w", err)
	}
	return k, nil
}

// ListKeys implements Store.
func (p *PostgresStore) ListKeys(ctx context.Context, orgID string) ([]APIKey, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+keyColumns+` FROM api_keys WHERE org_id = $1 ORDER BY created_at DESC, id`, orgID)
	if err != nil {
		return nil, fmt.Errorf("list keys: %w", err)
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, fmt.Errorf("scan key: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// RevokeKey implements Store.
func (p *PostgresStore) RevokeKey(ctx context.Context, orgID, keyID string, at time.Time) error {
	res, err := p.db.ExecContext(ctx, `
		UPDATE api_keys SET revoked_at = COALESCE(revoked_at, $3)
		WHERE id = $1 AND org_id = $2`, keyID, orgID, at)
	if err != nil {
		return fmt.Errorf("revoke key: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchKey implements Store.
func (p *PostgresStore) TouchKey(ctx context.Context, keyID string, at time.Time) error {
	if _, err := p.db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = $2 WHERE id = $1`, keyID, at); err != nil {
		return fmt.Errorf("touch key: %w", err)
	}
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scanKey(row scanner) (APIKey, error) {
	var k APIKey
	var used, revoked sql.NullTime
	if err := row.Scan(&k.ID, &k.OrgID, &k.Name, &k.Prefix, &k.TenantID, &k.CreatedBy, &k.CreatedAt, &used, &revoked); err != nil {
		return APIKey{}, err
	}
	if used.Valid {
		t := used.Time
		k.LastUsedAt = &t
	}
	if revoked.Valid {
		t := revoked.Time
		k.RevokedAt = &t
	}
	return k, nil
}
