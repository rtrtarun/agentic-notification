package rules

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/agentpulse/notification-service/pkg/policy"
)

// MemoryTenantStore keeps tenants' rules in process. Used without a database and in tests.
type MemoryTenantStore struct {
	mu    sync.Mutex
	rules map[string][]policy.TenantRule // by tenant, oldest first
}

// NewMemoryTenantStore returns an empty store.
func NewMemoryTenantStore() *MemoryTenantStore {
	return &MemoryTenantStore{rules: map[string][]policy.TenantRule{}}
}

// List returns the tenant's rules, oldest first.
func (m *MemoryTenantStore) List(ctx context.Context, tenantID string) ([]policy.TenantRule, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]policy.TenantRule(nil), m.rules[tenantID]...), nil
}

// Insert appends the rule unless its tenant already uses the name.
func (m *MemoryTenantStore) Insert(ctx context.Context, rule policy.TenantRule) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rules[rule.TenantID] {
		if r.Name == rule.Name {
			return false, nil
		}
	}
	m.rules[rule.TenantID] = append(m.rules[rule.TenantID], rule)
	return true, nil
}

// Delete removes the tenant's rule.
func (m *MemoryTenantStore) Delete(ctx context.Context, tenantID, id string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.rules[tenantID]
	for i, r := range list {
		if r.ID == id {
			// A new slice, so a list handed out earlier is never edited in place.
			m.rules[tenantID] = append(append([]policy.TenantRule(nil), list[:i]...), list[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

// TenantDB is the part of *sql.DB the PostgreSQL tenant store needs.
type TenantDB interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// PostgresTenantStore keeps rules in the tenant_rules table (see pkg/db). The console's
// policy_rules table, which both services rewrite as a whole, never holds a tenant rule.
type PostgresTenantStore struct{ db TenantDB }

// NewPostgresTenantStore returns a store over db.
func NewPostgresTenantStore(db TenantDB) *PostgresTenantStore { return &PostgresTenantStore{db: db} }

// List returns the tenant's rules, oldest first.
func (p *PostgresTenantStore) List(ctx context.Context, tenantID string) ([]policy.TenantRule, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id, body FROM tenant_rules WHERE tenant_id = $1 ORDER BY seq`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []policy.TenantRule
	for rows.Next() {
		var id string
		var body []byte
		if err := rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		var r policy.TenantRule
		if err := json.Unmarshal(body, &r); err != nil {
			return nil, fmt.Errorf("decode stored tenant rule: %w", err)
		}
		// The columns, not the body, say whose rule this is and what it is called by.
		r.ID, r.TenantID = id, tenantID
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate tenant rules: %w", err)
	}
	return out, nil
}

// Insert appends the rule unless its tenant already uses the name.
func (p *PostgresTenantStore) Insert(ctx context.Context, rule policy.TenantRule) (bool, error) {
	body, err := json.Marshal(rule)
	if err != nil {
		return false, err
	}
	res, err := p.db.ExecContext(ctx, `
		INSERT INTO tenant_rules (tenant_id, id, name, body) VALUES ($1, $2, $3, $4)
		ON CONFLICT (tenant_id, name) DO NOTHING`, rule.TenantID, rule.ID, rule.Name, string(body))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Delete removes the tenant's rule.
func (p *PostgresTenantStore) Delete(ctx context.Context, tenantID, id string) (bool, error) {
	res, err := p.db.ExecContext(ctx, `DELETE FROM tenant_rules WHERE tenant_id = $1 AND id = $2`, tenantID, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
