//go:build integration

package auth

import (
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresStoreContract runs the same checks as the memory store against a real database.
// It uses a database of its own: on the shared database, a TRUNCATE in another package's
// integration test could deadlock with these inserts (pq 40P01, seen in CI).
func TestPostgresStoreContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	storeContract(t, NewPostgresStore(conn))
}
