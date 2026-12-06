//go:build integration

package server

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// TestV1NotifyOnPostgreSQL runs Taskify's flow against a real database: rules, contact and
// preferences stored in PostgreSQL, notify, the dispatcher sending to the contact's address, the
// console reads showing nothing, and a repeat answering with the stored decision. It uses an
// isolated database because the dispatcher claims every tenant's queued jobs.
func TestV1NotifyOnPostgreSQL(t *testing.T) {
	conn, url := dbtest.OpenIsolatedURL(t)
	e := newNotifyEnv(t, func(c *config.Config) { c.DatabaseURL = url })
	e.setUpTaskify(t)
	e.mustOK(t, http.MethodPut, "/v1/tenants/"+notifyTenant+"/users/u1/preferences",
		`{"mutedEventTypes":["task.commented"]}`, http.StatusOK)

	assigned := e.notify(t, notifyBody("a1", "task.assigned", nil), http.StatusAccepted)
	if assigned.AttentionClass != "standard" || assigned.DecisionStatus != "queued" {
		t.Fatalf("assigned = %+v", assigned)
	}
	muted := e.notify(t, notifyBody("c1", "task.commented", nil), http.StatusAccepted)
	if muted.DecisionStatus != "digest" {
		t.Fatalf("muted = %+v", muted)
	}
	crit := e.notify(t, notifyBody("p1", "task.updated", func(m map[string]any) { payloadOf(m)["priority"] = "p1_critical" }), http.StatusAccepted)
	if crit.AttentionClass != "critical" || crit.DecisionStatus != "sent" || len(e.mail.sent()) != 1 {
		t.Fatalf("critical = %+v, %d mails", crit, len(e.mail.sent()))
	}

	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d %v", n, err)
	}
	msgs := e.mail.sent()
	if len(msgs) != 2 || strings.Join(msgs[1].rcpts, ",") != notifyAddr {
		t.Fatalf("mail = %+v", msgs)
	}

	// The rows carry the tenant, the person and the text; the console sees none of them.
	var tenantID, recipient, title string
	var inApp bool
	err := conn.QueryRowContext(context.Background(),
		`SELECT tenant_id, recipient_id, title, in_app FROM events WHERE id = $1`, assigned.ID).Scan(&tenantID, &recipient, &title, &inApp)
	if err != nil || tenantID != notifyTenant || recipient != "u1" || title != "Task a1" || !inApp {
		t.Fatalf("event row = %q %q %q %v, %v", tenantID, recipient, title, inApp, err)
	}
	var direct, queued int
	scan := func(q string, dst *int) {
		if err := conn.QueryRowContext(context.Background(), q, crit.ID).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	scan(`SELECT COUNT(*) FROM delivery_jobs WHERE event_id = $1 AND direct AND tenant_id <> 'default'`, &direct)
	scan(`SELECT COUNT(*) FROM delivery_jobs WHERE event_id = $1 AND NOT direct`, &queued)
	if direct != 1 || queued != 0 {
		t.Errorf("critical delivery rows: %d direct, %d queued", direct, queued)
	}
	assertNoDefaultTenantRows(t, conn)
	if ev := decode[struct{ Events []any }](t, e.do(http.MethodGet, "/events", "")); len(ev.Events) != 0 {
		t.Errorf("/events shows %d tenant events", len(ev.Events))
	}
	if d := decode[deliveriesBody](t, e.do(http.MethodGet, "/api/deliveries", "")); len(d.Deliveries) != 0 {
		t.Errorf("/api/deliveries shows tenant jobs")
	}

	// A repeat answers 200 with the values stored in PostgreSQL.
	for id, want := range map[string]notifyAnswer{
		"a1": assigned, "c1": muted, "p1": crit,
	} {
		typ := map[string]string{"a1": "task.assigned", "c1": "task.commented", "p1": "task.updated"}[id]
		got := e.notify(t, notifyBody(id, typ, nil), http.StatusOK)
		if !got.Duplicate || got.ID != want.ID || got.AttentionClass != want.AttentionClass || got.DecisionStatus != want.DecisionStatus {
			t.Errorf("repeat of %s = %+v, want the stored %+v", id, got, want)
		}
	}
	if len(e.mail.sent()) != 2 {
		t.Errorf("a repeat sent mail: %d", len(e.mail.sent()))
	}
}

// assertNoDefaultTenantRows checks nothing of this flow landed in the console workspace.
func assertNoDefaultTenantRows(t *testing.T, conn *sql.DB) {
	t.Helper()
	for _, table := range []string{"events", "delivery_jobs"} {
		var n int
		if err := conn.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM `+table+` WHERE tenant_id = 'default'`).Scan(&n); err != nil { //nolint:gosec // table names are constants of this test
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s has %d rows in the default workspace", table, n)
		}
	}
}
