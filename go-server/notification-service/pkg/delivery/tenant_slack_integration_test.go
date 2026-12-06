//go:build integration

package delivery

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/notification"
)

// pgSlackRig is the real dispatcher over the PostgreSQL queue with the bot wired to a fake Slack.
// It uses an isolated database because the dispatcher claims tenant jobs across tenants.
func pgSlackRig(t *testing.T, api *fakeSlackAPI, workspace Provider, links ActionLinker) (*Dispatcher, *Outbox, *PostgresStore) {
	t.Helper()
	conn := dbtest.OpenIsolated(t)
	store := NewPostgresStore(conn)
	targets := Targets{Slack: []string{"https://hooks.slack.com/services/SECRET"}}
	now := time.Now().UTC().Truncate(time.Second)
	out := NewOutbox(store, targets, map[string][]string{"standard": {ChannelSlack}})
	out.now = func() time.Time { return now.Add(-time.Minute) }
	d := NewDispatcher(store, targets, map[string]Provider{ChannelSlack: workspace}, nil).
		WithClock(func() time.Time { return now }).WithRetryPolicy(3, time.Minute).
		WithRecipients(slackDirectory()).WithTenantSlack(newTestBot(t, api), links)
	return d, out, store
}

func TestPostgresQueuedTenantSlackJobReachesTheFakeSlackAsOneDM(t *testing.T) {
	api := newFakeSlackAPI(t)
	workspace := &scriptedProvider{}
	links := &fakeLinker{links: []notification.ActionLink{{Key: "view", Label: "Open", URL: "https://app.example/t/1"}}}
	d, out, store := pgSlackRig(t, api, workspace, links)
	ctx := context.Background()

	if n, err := out.Enqueue(ctx, tenantMsg("pg-dm-1", ChannelSlack)); err != nil || n != 1 {
		t.Fatalf("enqueue = %d, %v", n, err)
	}
	// A workspace Slack job queued alongside still goes to the webhook.
	if n, err := out.Enqueue(ctx, Message{EventID: "pg-ws-1", Class: "standard", Title: "t", Body: "b", Group: "g"}); err != nil || n != 1 {
		t.Fatalf("enqueue workspace = %d, %v", n, err)
	}
	if n, err := d.RunOnce(ctx); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	calls := api.recorded()
	if len(calls) != 1 || calls[0].Body["channel"] != testSlackUser {
		t.Fatalf("slack calls = %+v", calls)
	}
	button := calls[0].Body["blocks"].([]any)[1].(map[string]any)["elements"].([]any)[0].(map[string]any)
	if button["action_id"] != "ap_action_view" {
		t.Fatalf("button = %+v", button)
	}
	if len(workspace.reqs) != 1 || len(workspace.reqs[0].SlackWebhookURLs) != 1 || len(workspace.reqs[0].SlackUserIDs) != 0 {
		t.Fatalf("workspace requests = %+v", workspace.reqs)
	}
	if again, _ := d.RunOnce(ctx); again != 0 {
		t.Fatal("a sent job was claimed again")
	}
	_ = store
}

func TestPostgresPermanentSlackErrorMakesTheTenantJobDead(t *testing.T) {
	api := newFakeSlackAPI(t)
	api.answer(200, `{"ok":false,"error":"account_inactive"}`)
	d, out, store := pgSlackRig(t, api, &scriptedProvider{}, nil)
	ctx := context.Background()
	if _, err := out.Enqueue(ctx, tenantMsg("pg-dm-2", ChannelSlack)); err != nil {
		t.Fatal(err)
	}
	if n, err := d.RunOnce(ctx); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	jobs, err := store.ClaimTenant(ctx, time.Now().Add(100*time.Hour), time.Minute, 10)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("a dead job was claimable: %+v %v", jobs, err)
	}
	var lastError, status string
	row := store.db.QueryRowContext(ctx, `SELECT status, last_error FROM delivery_jobs WHERE event_id = $1`, "pg-dm-2")
	if err := row.Scan(&status, &lastError); err != nil {
		t.Fatal(err)
	}
	if Status(status) != StatusDead || !strings.Contains(lastError, "account_inactive") || strings.Contains(lastError, testSlackToken) || strings.Contains(lastError, testSlackUser) {
		t.Fatalf("status %q last_error %q", status, lastError)
	}
}
