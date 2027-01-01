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

// TestPostgresTenantPreferencesBinaryParameters runs the contract with binary_parameters=yes.
func TestPostgresTenantPreferencesBinaryParameters(t *testing.T) {
	tenantStoreContract(t, NewPostgresTenantStore(dbtest.OpenBinary(t)))
}
