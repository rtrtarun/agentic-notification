//go:build integration

package rules

import (
	"context"
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// TestPostgresTenantStoreContract runs the contract against a real database.
func TestPostgresTenantStoreContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "tenant_rules")
	tenantStoreContract(t, NewPostgresTenantStore(conn))
}

// A console edit replaces the whole of policy_rules; tenant rules must survive it and
// never appear among the console's rules.
func TestConsoleRuleReplaceLeavesTenantRulesAlone(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "tenant_rules", "policy_rules")
	ctx := context.Background()
	tenants := NewTenantService(NewPostgresTenantStore(conn))
	if _, err := tenants.Create(ctx, validTenantRule("t1", "mine")); err != nil {
		t.Fatal(err)
	}
	console := NewPostgresStore(conn)
	if err := console.Replace(ctx, []policy.Rule{{ID: "w1", Name: "workspace"}}); err != nil {
		t.Fatal(err)
	}
	if list, err := tenants.List(ctx, "t1"); err != nil || len(list) != 1 {
		t.Fatalf("tenant rules after a console replace = %+v %v", list, err)
	}
	if list, err := console.List(ctx); err != nil || len(list) != 1 || list[0].Name != "workspace" {
		t.Fatalf("console rules = %+v %v", list, err)
	}
}

// TestPostgresTenantStoreBinaryParameters runs the contract with binary_parameters=yes.
func TestPostgresTenantStoreBinaryParameters(t *testing.T) {
	tenantStoreContract(t, NewPostgresTenantStore(dbtest.OpenBinary(t)))
}

// TestPostgresStoreBinaryParameters replaces and reads the console rules with binary_parameters=yes.
// A new database cannot start when this write fails.
func TestPostgresStoreBinaryParameters(t *testing.T) {
	ctx := context.Background()
	store := NewPostgresStore(dbtest.OpenBinary(t))
	if err := store.Replace(ctx, []policy.Rule{{ID: "w1", Name: "workspace"}}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if list, err := store.List(ctx); err != nil || len(list) != 1 || list[0].Name != "workspace" {
		t.Fatalf("console rules = %+v %v", list, err)
	}
}
