//go:build integration

package event

import (
	"context"
	"database/sql"
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresTenantContract runs the tenant-row contract against a real database. It uses an
// isolated database because the contract must see every row.
func TestPostgresTenantContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	tenantContract(t, NewPostgresRepository(conn))
}

// TestPostgresSaveWritesTenantColumns reads the new columns back with plain SQL.
func TestPostgresSaveWritesTenantColumns(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	repo := NewPostgresRepository(conn)
	ctx := context.Background()
	if err := repo.Save(ctx, tenantEvent("col-tenant", DecisionQueued, false)); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, Event{ID: "col-default", Source: "github", EventType: "push", Payload: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	type row struct {
		tenant, recipient, key, title, body string
		recipientNull, keyNull, inApp       bool
	}
	read := func(id string) row {
		var r row
		var rec, key sql.NullString
		err := conn.QueryRowContext(ctx, `SELECT tenant_id, recipient_id, idempotency_key, in_app, title, body FROM events WHERE id = $1`, id).
			Scan(&r.tenant, &rec, &key, &r.inApp, &r.title, &r.body)
		if err != nil {
			t.Fatal(err)
		}
		r.recipient, r.key, r.recipientNull, r.keyNull = rec.String, key.String, !rec.Valid, !key.Valid
		return r
	}
	if got := read("col-tenant"); got.tenant != "acme" || got.recipient != "u1" || got.key != "key-col-tenant" ||
		!got.inApp || got.title != "Assigned" || got.body != "You have a task" {
		t.Errorf("tenant row = %+v", got)
	}
	if got := read("col-default"); got.tenant != "default" || !got.recipientNull || !got.keyNull || got.inApp || got.title != "" || got.body != "" {
		t.Errorf("default row = %+v", got)
	}
	// The same idempotency key under the same tenant is refused by the unique index.
	dup := tenantEvent("col-other", DecisionQueued, false)
	dup.IdempotencyKey = "key-col-tenant"
	if err := repo.Save(ctx, dup); err == nil {
		t.Error("a second event with the same tenant and idempotency key must be refused")
	}
}

// TestPostgresRecipientContract runs the feedback lookup contract against a real database.
func TestPostgresRecipientContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	recipientContract(t, NewPostgresRepository(conn))
}

// TestPostgresWorkspaceContract runs the workspace-view contract against a real database.
func TestPostgresWorkspaceContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	workspaceContract[*PostgresRepository](t, NewPostgresRepository(conn))
}

// TestPostgresTenantContractBinaryParameters stores the JSONB payload with binary_parameters=yes.
func TestPostgresTenantContractBinaryParameters(t *testing.T) {
	tenantContract(t, NewPostgresRepository(dbtest.OpenBinary(t)))
}
