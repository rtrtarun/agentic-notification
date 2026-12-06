//go:build integration

package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestTenantPreferencesConstraints proves the table's CHECK constraints on a real database:
// quiet hours are all set or all empty, and the mutes are a JSON array.
func TestTenantPreferencesConstraints(t *testing.T) {
	conn := dbtest.Open(t) // Open applies the migrations
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const tenantID = "migrate-check-tenant"
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), `DELETE FROM tenant_preferences WHERE tenant_id = $1`, tenantID)
	})
	refused := []string{
		`INSERT INTO tenant_preferences (tenant_id, user_id, quiet_start) VALUES ($1, 'u1', '22:00')`,
		`INSERT INTO tenant_preferences (tenant_id, user_id, quiet_start, quiet_end) VALUES ($1, 'u2', '22:00', '07:00')`,
		`INSERT INTO tenant_preferences (tenant_id, user_id, muted_event_types) VALUES ($1, 'u3', '{"a":1}')`,
	}
	for _, stmt := range refused {
		if _, err := conn.ExecContext(ctx, stmt, tenantID); err == nil {
			t.Errorf("the constraint must refuse: %s", stmt)
		}
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO tenant_preferences (tenant_id, user_id) VALUES ($1, 'u4')`, tenantID); err != nil {
		t.Fatalf("an all-default row must be accepted: %v", err)
	}
}
