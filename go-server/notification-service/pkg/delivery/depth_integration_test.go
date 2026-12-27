//go:build integration

package delivery

import (
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

func TestPostgresStoreDepth(t *testing.T) {
	depthContract(t, NewPostgresStore(dbtest.OpenIsolated(t)))
}
