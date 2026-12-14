//go:build integration

package feedback

import (
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
)

// TestPostgresStoreContract runs the same checks as the memory store against a real database.
func TestPostgresStoreContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "feedback")
	storeContract(t, NewPostgresStore(conn))
}

// TestPostgresTenantStoreContract runs the tenant contract (two tenants, idempotent ids, the
// console store blind to tenant rows) against a real database.
func TestPostgresTenantStoreContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "feedback")
	tenantStoreContract(t, NewPostgresStore(conn))
}

// TestPostgresTenantSignalCounterContract runs the counter fixture through the grouped query.
func TestPostgresTenantSignalCounterContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	store := NewPostgresStore(conn)
	signalCounterContract(t, store, event.NewPostgresRepository(conn), store)
}
