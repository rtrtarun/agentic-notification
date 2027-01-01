//go:build integration

package overrides

import (
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresStoreContract runs the same checks as the memory store against a real database.
func TestPostgresStoreContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "overrides")
	storeContract(t, NewPostgresStore(conn))
}

// TestPostgresStoreBinaryParameters runs the contract with binary_parameters=yes.
func TestPostgresStoreBinaryParameters(t *testing.T) {
	storeContract(t, NewPostgresStore(dbtest.OpenBinary(t)))
}
