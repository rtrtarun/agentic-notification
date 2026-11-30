//go:build integration

package contacts

import (
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresStoreContract runs the contract against a real database.
func TestPostgresStoreContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "contacts")
	storeContract(t, NewPostgresStore(conn))
}
