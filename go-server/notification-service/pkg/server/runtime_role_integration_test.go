//go:build integration

package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// runtimeRoleSQL is the operator's file that makes the least-privilege runtime role (milestone 49h, D5).
const runtimeRoleSQL = "../../../../deploy/postgres/runtime-role.sql"

const runtimeRole = "attention_runtime"

// TestRuntimeRoleWithoutDDLRunsTheServiceOnlyWithMigrateOnStartOff (milestone 49h, D5) runs the
// operator's deploy/postgres/runtime-role.sql on a migrated database. The runtime role cannot migrate,
// so a start with MIGRATE_ON_START on fails; with it off the service starts, and a critical event is
// still delivered inline with the runtime role's rights only.
func TestRuntimeRoleWithoutDDLRunsTheServiceOnlyWithMigrateOnStartOff(t *testing.T) {
	admin := dbtest.Open(t)
	ctx := context.Background()
	var existed bool
	if err := admin.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, runtimeRole).Scan(&existed); err != nil {
		t.Fatalf("look up role: %v", err)
	}
	if existed {
		t.Skipf("role %s already exists on the test server; the test does not touch a role it did not make", runtimeRole)
	}
	// Registered before the isolated database, so it runs after the database is dropped.
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+runtimeRole); err != nil {
			t.Errorf("drop role: %v", err)
		}
	})

	conn, adminURL := dbtest.OpenIsolatedURL(t)
	script, err := os.ReadFile(runtimeRoleSQL)
	if err != nil {
		t.Fatalf("read %s: %v", runtimeRoleSQL, err)
	}
	for i := 0; i < 2; i++ { // the file must be safe to run again
		if _, err := conn.ExecContext(ctx, string(script)); err != nil {
			t.Fatalf("run %s (pass %d): %v", runtimeRoleSQL, i+1, err)
		}
	}
	password := randomHex(t)
	if _, err := conn.ExecContext(ctx, `ALTER ROLE `+runtimeRole+` PASSWORD '`+password+`'`); err != nil {
		t.Fatalf("set password: %v", err)
	}
	runtimeURL := withUser(t, adminURL, runtimeRole, password)

	// The runtime role cannot run the migrations, so the default start fails.
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.APIKey, cfg.AllowUnsignedWebhooks, cfg.DatabaseURL = testAPIKey, true, runtimeURL
	if s, err := NewServer(ctx, cfg, slog.New(slog.NewTextHandler(&strings.Builder{}, nil))); err == nil {
		_ = s.closeAll()
		t.Fatal("the runtime role ran the migrations: it must have no DDL rights")
	} else if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("start with migrations: %v, want permission denied", err)
	}

	// MIGRATE_ON_START=false: the service starts, and the critical path works with row rights only.
	e := newNotifyEnv(t, func(c *config.Config) {
		c.DatabaseURL, c.MigrateOnStartDisabled = runtimeURL, true
	})
	e.setUpTaskify(t)
	crit := e.notify(t, notifyBody("r1", "task.updated", func(m map[string]any) { payloadOf(m)["priority"] = "p1_critical" }), http.StatusAccepted)
	if crit.AttentionClass != "critical" || crit.DecisionStatus != "sent" || len(e.mail.sent()) != 1 {
		t.Fatalf("critical = %+v, %d mails", crit, len(e.mail.sent()))
	}

	// The runtime role really has no DDL rights.
	runtime, err := sql.Open("postgres", runtimeURL)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	for _, stmt := range []string{
		`CREATE TABLE not_allowed (id TEXT)`,
		`ALTER TABLE events ADD COLUMN not_allowed TEXT`,
		`DROP TABLE events`,
		`TRUNCATE events`,
	} {
		if _, err := runtime.ExecContext(ctx, stmt); err == nil {
			t.Errorf("%q succeeded for the runtime role", stmt)
		}
	}
}

func randomHex(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b[:])
}

func withUser(t *testing.T, raw, user, password string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse database URL: %v", err)
	}
	u.User = url.UserPassword(user, password)
	return u.String()
}
