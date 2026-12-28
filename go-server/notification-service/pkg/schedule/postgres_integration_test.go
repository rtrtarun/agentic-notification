//go:build integration

package schedule

import (
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresStoreContract runs the memory store checks on a real database. It uses a separate
// database. Thus no other test holds a lease with the same name.
func TestPostgresStoreContract(t *testing.T) {
	storeContract(t, NewPostgresStore(dbtest.OpenIsolated(t)))
}
