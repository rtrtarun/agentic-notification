//go:build integration

package attention

import (
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresDigestStoreContract runs the same checks as the memory store against a real database.
func TestPostgresDigestStoreContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "digests")
	digestStoreContract(t, NewPostgresDigestStore(conn))
}

// TestPostgresDigestStoreBinaryParameters runs the contract with binary_parameters=yes.
func TestPostgresDigestStoreBinaryParameters(t *testing.T) {
	digestStoreContract(t, NewPostgresDigestStore(dbtest.OpenBinary(t)))
}
