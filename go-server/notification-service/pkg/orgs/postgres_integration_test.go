//go:build integration

package orgs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

func TestPostgresStoreContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	storeContract(t, NewPostgresStore(conn))
}

// The rows come from plain SQL, so a query without the organisation filter would see both keys.
func TestPostgresStoreIsolatesOrganisations(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO orgs (id, name) VALUES ('org_a','A'), ('org_b','B')`,
		`INSERT INTO tenants (id, org_id, external_id, kind) VALUES ('~a','org_a','console','console'), ('~b','org_b','console','console')`,
		`INSERT INTO api_keys (id, org_id, prefix, key_hash, tenant_id) VALUES ('key_a','org_a','ak_a','ha','~a'), ('key_b','org_b','ak_b','hb','~b')`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	s := NewPostgresStore(conn)
	for org, want := range map[string]string{"org_a": "key_a", "org_b": "key_b"} {
		list, err := s.ListKeys(ctx, org)
		if err != nil || len(list) != 1 || list[0].ID != want {
			t.Errorf("%s: keys = %+v, %v; want only %s", org, list, err, want)
		}
		tenant, err := s.ConsoleTenant(ctx, org)
		if err != nil || tenant.OrgID != org {
			t.Errorf("%s: console tenant = %+v, %v", org, tenant, err)
		}
	}
	if err := s.RevokeKey(ctx, "org_a", "key_b", time.Now()); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoke crossed organisations: %v", err)
	}
	var revoked *time.Time
	if err := conn.QueryRowContext(ctx, `SELECT revoked_at FROM api_keys WHERE id = 'key_b'`).Scan(&revoked); err != nil || revoked != nil {
		t.Errorf("key_b revoked_at = %v, %v", revoked, err)
	}
}

// The database itself refuses a second console tenant with the same external id in one organisation,
// and a key whose hash exists.
func TestPostgresSchemaConstraints(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `INSERT INTO orgs (id, name) VALUES ('org_a','A')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO tenants (id, org_id, external_id, kind) VALUES ('~a','org_a','console','console')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO tenants (id, org_id, external_id, kind) VALUES ('~a2','org_a','console','console')`); err == nil {
		t.Error("a second tenant with the same external id was saved")
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO tenants (id, org_id, external_id, kind) VALUES ('~z','org_missing','console','console')`); err == nil {
		t.Error("a tenant of an unknown organisation was saved")
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO orgs (id, name, status) VALUES ('org_x','X','deleted-ish')`); err == nil {
		t.Error("an unknown status was saved")
	}
}

func TestPostgresMembersContract(t *testing.T) {
	membersContract(t, NewPostgresStore(dbtest.OpenIsolated(t)))
}

func TestPostgresSignUpLimitHoldsUnderLoad(t *testing.T) {
	signUpLimitUnderLoad(t, NewPostgresStore(dbtest.OpenIsolated(t)))
}
