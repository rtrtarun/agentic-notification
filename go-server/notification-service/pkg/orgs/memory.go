package orgs

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

// errDuplicate is what the memory store answers for an id or hash that exists.
var errDuplicate = errors.New("duplicate")

// MemoryStore keeps organisations in this process. It is used without a database and in tests.
type MemoryStore struct {
	mu      sync.Mutex
	orgs    map[string]Org
	tenants map[string]Tenant     // by id
	keys    map[string]APIKey     // by id
	hashes  map[string]string     // hash to key id
	members map[string]Membership // by user id
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{orgs: map[string]Org{}, tenants: map[string]Tenant{}, keys: map[string]APIKey{}, hashes: map[string]string{}, members: map[string]Membership{}}
}

// CreateOrg implements Store.
func (m *MemoryStore) CreateOrg(ctx context.Context, org Org, console Tenant) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.createOrg(org, console)
}

// createOrg saves an organisation and its console tenant. The caller holds m.mu.
func (m *MemoryStore) createOrg(org Org, console Tenant) error {
	if _, ok := m.orgs[org.ID]; ok {
		return errDuplicate
	}
	if _, ok := m.tenants[console.ID]; ok {
		return errDuplicate
	}
	for _, t := range m.tenants {
		if t.OrgID == console.OrgID && t.ExternalID == console.ExternalID {
			return errDuplicate
		}
	}
	m.orgs[org.ID] = org
	m.tenants[console.ID] = console
	return nil
}

// GetOrg implements Store.
func (m *MemoryStore) GetOrg(ctx context.Context, id string) (Org, error) {
	if err := ctx.Err(); err != nil {
		return Org{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orgs[id]
	if !ok {
		return Org{}, ErrNotFound
	}
	return o, nil
}

// ListOrgs implements Store.
func (m *MemoryStore) ListOrgs(ctx context.Context) ([]Org, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Org, 0, len(m.orgs))
	for _, o := range m.orgs {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// UpdateOrg implements Store.
func (m *MemoryStore) UpdateOrg(ctx context.Context, id string, c Changes) (Org, error) {
	if err := ctx.Err(); err != nil {
		return Org{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orgs[id]
	if !ok {
		return Org{}, ErrNotFound
	}
	if c.Name != nil {
		o.Name = *c.Name
	}
	if c.Status != nil {
		o.Status = *c.Status
	}
	m.orgs[id] = o
	return o, nil
}

// ConsoleTenant implements Store.
func (m *MemoryStore) ConsoleTenant(ctx context.Context, orgID string) (Tenant, error) {
	if err := ctx.Err(); err != nil {
		return Tenant{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tenants {
		if t.OrgID == orgID && t.Kind == KindConsole {
			return t, nil
		}
	}
	return Tenant{}, ErrNotFound
}

// CreateKey implements Store.
func (m *MemoryStore) CreateKey(ctx context.Context, key APIKey, hash string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.orgs[key.OrgID]; !ok {
		return ErrNotFound
	}
	if _, ok := m.keys[key.ID]; ok {
		return errDuplicate
	}
	if _, ok := m.hashes[hash]; ok {
		return errDuplicate
	}
	m.keys[key.ID] = key
	m.hashes[hash] = key.ID
	return nil
}

// KeyByHash implements Store.
func (m *MemoryStore) KeyByHash(ctx context.Context, hash string) (APIKey, error) {
	if err := ctx.Err(); err != nil {
		return APIKey{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.hashes[hash]
	if !ok {
		return APIKey{}, ErrNotFound
	}
	return m.keys[id], nil
}

// ListKeys implements Store.
func (m *MemoryStore) ListKeys(ctx context.Context, orgID string) ([]APIKey, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []APIKey{}
	for _, k := range m.keys {
		if k.OrgID == orgID {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// RevokeKey implements Store.
func (m *MemoryStore) RevokeKey(ctx context.Context, orgID, keyID string, at time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[keyID]
	if !ok || k.OrgID != orgID {
		return ErrNotFound
	}
	if k.RevokedAt == nil {
		k.RevokedAt = &at
		m.keys[keyID] = k
	}
	return nil
}

// TouchKey implements Store.
func (m *MemoryStore) TouchKey(ctx context.Context, keyID string, at time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[keyID]
	if !ok {
		return ErrNotFound
	}
	k.LastUsedAt = &at
	m.keys[keyID] = k
	return nil
}

// CreateOrgForMember implements Store.
func (m *MemoryStore) CreateOrgForMember(ctx context.Context, org Org, console Tenant, member Membership, limit int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.members) >= limit {
		return ErrSignupFull
	}
	if _, ok := m.members[member.UserID]; ok {
		return errDuplicate
	}
	if err := m.createOrg(org, console); err != nil {
		return err
	}
	m.members[member.UserID] = member
	return nil
}

// MembershipOf implements Store.
func (m *MemoryStore) MembershipOf(ctx context.Context, userID string) (Membership, error) {
	if err := ctx.Err(); err != nil {
		return Membership{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	member, ok := m.members[userID]
	if !ok {
		return Membership{}, ErrNotFound
	}
	return member, nil
}

// CountMembers implements Store.
func (m *MemoryStore) CountMembers(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.members), nil
}
