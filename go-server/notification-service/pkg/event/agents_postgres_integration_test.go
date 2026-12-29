//go:build integration

package event

import (
	"context"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestPostgresAgentContract runs on an isolated database, because the read covers every event in
// the table.
func TestPostgresAgentContract(t *testing.T) {
	agentContract(t, NewPostgresRepository(dbtest.OpenIsolated(t)))
}

// The rows come from plain SQL, so a query without the tenant filter would see both of them.
func TestPostgresAgentActivityIsolatesTenants(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `INSERT INTO events (id, source, event_type, attention_class, tenant_id, agent_name) VALUES
		('i-1','agent','agent.plan','standard','default','bot'),
		('i-2','agent','agent.error','critical','org-b','bot'),
		('i-3','agent','agent.plan','standard','org-b','theirs')`); err != nil {
		t.Fatal(err)
	}
	r := NewPostgresRepository(conn)
	for name, want := range map[string]int{"": 1, "bot": 1, "theirs": 0} {
		got, err := r.AgentActivity(ctx, DefaultTenant, name, time.Now().Add(-time.Hour))
		if err != nil || len(got) != want {
			t.Fatalf("name %q: %+v, %v; want %d entries", name, got, err, want)
		}
		if want == 1 && (got[0].Steps != 1 || got[0].Failures != 0 || got[0].WorstClass != AttentionStandard) {
			t.Errorf("name %q counts the rows of another tenant: %+v", name, got[0])
		}
	}
}
