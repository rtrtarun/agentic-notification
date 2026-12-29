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

// TestOpenSignupGivesEachPersonTheirOwnWorkspaceOnPostgreSQL runs the sign-up test of the MVP
// path, step 3, against a real database: accounts, memberships and every read are SQL.
func TestOpenSignupGivesEachPersonTheirOwnWorkspaceOnPostgreSQL(t *testing.T) {
	_, url := dbtest.OpenIsolatedURL(t)
	p := newIdP(t)
	openSignupIsolation(t, newSignupServer(t, p, 2, func(c *config.Config) { c.DatabaseURL = url }), p)
}

// TestHostedWorkspacesGetTheirOwnAlertsOnPostgreSQL runs the pipeline test of the MVP path,
// step 4, against a real database: every event, state and trail row is SQL.
func TestHostedWorkspacesGetTheirOwnAlertsOnPostgreSQL(t *testing.T) {
	_, url := dbtest.OpenIsolatedURL(t)
	hostedPipelineIsolation(t, newAuthServer(t, func(c *config.Config) {
		c.HostedMode = true
		c.DatabaseURL = url
	}))
}
