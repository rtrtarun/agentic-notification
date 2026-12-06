//go:build integration

package preferences

import (
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresTenantPreferencesContract runs the tenant store contract against a real database.
func TestPostgresTenantPreferencesContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "tenant_preferences")
	tenantStoreContract(t, NewPostgresTenantStore(conn))
}
