//go:build integration

package server

import (
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestWorkspacesSeeOnlyTheirOwnRowsOnPostgreSQL runs the two-workspace test of milestone 50d
// against a real database, where every console read is SQL.
func TestWorkspacesSeeOnlyTheirOwnRowsOnPostgreSQL(t *testing.T) {
	_, url := dbtest.OpenIsolatedURL(t)
	workspaceReadIsolation(t, newAuthServer(t, func(c *config.Config) {
		c.HostedMode = true
		c.DatabaseURL = url
	}))
}
