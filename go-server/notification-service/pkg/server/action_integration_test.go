//go:build integration

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

// TestActionLinkOnPostgreSQL runs the click flow against a real database: a notification stored
// by POST /v1/notify (its time stamped by the database), a token minted from the stored row, a
// GET that writes nothing, twenty concurrent POSTs that write exactly one token mark, one
// callback job and one signal, and one signed callback received by the app. It uses an isolated
// database because the dispatcher claims every tenant's queued jobs.
func TestActionLinkOnPostgreSQL(t *testing.T) {
	conn, url := dbtest.OpenIsolatedURL(t)
	e := newNotifyEnv(t, func(c *config.Config) { actionConfig(c); c.DatabaseURL = url })
	e.setUpTaskify(t)
	app := newFakeApp(t, 200)
	if _, err := e.s.callbacks.Set(context.Background(), notifyTenant, app.srv.URL+"/hook"); err != nil {
		t.Fatal(err)
	}
	got := e.notify(t, notifyBody("a1", "task.assigned", nil), http.StatusAccepted)

	stored, ok, err := e.s.eventRepo.(actions.Events).GetForRecipient(context.Background(), notifyTenant, "u1", got.ID)
	if err != nil || !ok || stored.Title != "Task a1" {
		t.Fatalf("stored event = %+v %v %v", stored, ok, err)
	}
	tok, err := e.s.actions.Codec().Mint(notifyTenant, "u1", got.ID, "complete", stored.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	csrf := e.s.actions.CSRF(tok)

	rr := call(e.s, http.MethodGet, "/v1/actions/"+tok, "", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Task a1") {
		t.Fatalf("GET = %d %s", rr.Code, rr.Body.String())
	}
	count := func(q string) int {
		var n int
		if err := conn.QueryRowContext(context.Background(), q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(`SELECT COUNT(*) FROM action_tokens_used`) != 0 || count(`SELECT COUNT(*) FROM delivery_jobs WHERE channel = 'callback'`) != 0 {
		t.Fatal("a GET wrote something")
	}

	var wg sync.WaitGroup
	codes := make(chan *httptest.ResponseRecorder, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- call(e.s, http.MethodPost, "/v1/actions/"+tok, "csrf="+csrf, formType)
		}()
	}
	wg.Wait()
	close(codes)
	done, already := 0, 0
	for r := range codes {
		switch {
		case r.Code == http.StatusOK && strings.Contains(r.Body.String(), "Done"):
			done++
		case r.Code == http.StatusOK && strings.Contains(r.Body.String(), "This was already done"):
			already++
		default:
			t.Fatalf("POST = %d %s", r.Code, r.Body.String())
		}
	}
	if done != 1 || already != 19 {
		t.Fatalf("%d done and %d already done, want 1 and 19", done, already)
	}
	if n := count(`SELECT COUNT(*) FROM action_tokens_used`); n != 1 {
		t.Fatalf("%d token marks", n)
	}
	if n := count(`SELECT COUNT(*) FROM delivery_jobs WHERE channel = 'callback'`); n != 1 {
		t.Fatalf("%d callback jobs", n)
	}
	if rows := tenantFeedbackRows(t, e.s, notifyTenant); len(rows) != 1 || rows[0].Action != feedback.SignalActed || rows[0].TaskID != "a1" {
		t.Fatalf("signals = %+v", rows)
	}
	var stray int
	if err := conn.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM action_tokens_used WHERE token_hash = $1`, tok).Scan(&stray); err != nil || stray != 0 {
		t.Fatalf("the token itself must never be stored: %d rows, %v", stray, err)
	}

	// The queued email is not the callback: run the dispatcher until the callback has gone out.
	if _, err := e.s.dispatcher.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(app.bodies) != 1 || !strings.Contains(app.bodies[0], `"action":"complete","taskId":"a1"`) {
		t.Fatalf("the app received %v", app.bodies)
	}
}
