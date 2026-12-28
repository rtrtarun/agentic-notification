//go:build integration

package agents

import (
	"context"
	"errors"
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

func TestPostgresStoreContract(t *testing.T) {
	conn := dbtest.Open(t)
	dbtest.Clear(t, conn, "agents")
	storeContract(t, NewPostgresStore(conn))
}

// The rows come from plain SQL, so a query without the tenant filter would see both of them.
func TestPostgresStoreIsolatesTenants(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `INSERT INTO agents (tenant_id, name) VALUES ('default','mine'), ('org-b','theirs')`); err != nil {
		t.Fatal(err)
	}
	s := NewPostgresStore(conn)
	for tenantID, want := range map[string]string{"default": "mine", "org-b": "theirs"} {
		list, err := s.List(ctx, tenantID)
		if err != nil || len(list) != 1 || list[0].Name != want {
			t.Errorf("%s: list = %+v, %v; want only %s", tenantID, list, err, want)
		}
	}
	if _, err := s.Get(ctx, "default", "theirs"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get crossed tenants: %v", err)
	}
	if err := s.Delete(ctx, "default", "theirs"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete crossed tenants: %v", err)
	}
}
