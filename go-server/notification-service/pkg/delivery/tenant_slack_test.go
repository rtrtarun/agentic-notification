package delivery

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/notification"
)

// fakeLinker is an ActionLinker with fixed buttons; calls counts its use.
type fakeLinker struct {
	links []notification.ActionLink
	err   error
	calls int
}

func (f *fakeLinker) ActionLinks(context.Context, Job) ([]notification.ActionLink, error) {
	f.calls++
	return f.links, f.err
}

// slackTenantSetup is tenantSetup with the bot wired to a fake Slack API. Workspace Slack still
// goes through the webhook provider w, so a test can prove the two never mix.
func slackTenantSetup(t *testing.T, api *fakeSlackAPI, w Provider, dir Recipients, links ActionLinker) (*Dispatcher, *Outbox, *MemoryStore, *clock) {
	t.Helper()
	d, out, store, clk := tenantSetup(w, dir)
	d.WithTenantSlack(newTestBot(t, api), links)
	return d, out, store, clk
}

func slackDirectory() *fakeDirectory {
	return &fakeDirectory{addr: map[string]string{"acme|u1|slack": testSlackUser, "acme|u1|email": "a@b.example"}}
}

func TestDispatcherSendsTenantSlackDirectMessageWithButtons(t *testing.T) {
	api := newFakeSlackAPI(t)
	workspace := &scriptedProvider{}
	links := &fakeLinker{links: []notification.ActionLink{{Key: "complete", Label: "Mark done", URL: "https://app.example/v1/actions/TOK"}}}
	d, out, store, _ := slackTenantSetup(t, api, workspace, slackDirectory(), links)
	if n, err := out.Enqueue(context.Background(), tenantMsg("n-1", ChannelSlack)); err != nil || n != 1 {
		t.Fatalf("enqueue = %d, %v", n, err)
	}
	if n, err := d.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	calls := api.recorded()
	if len(calls) != 1 || calls[0].Body["channel"] != testSlackUser {
		t.Fatalf("slack calls = %+v", calls)
	}
	blocks := calls[0].Body["blocks"].([]any)
	button := blocks[1].(map[string]any)["elements"].([]any)[0].(map[string]any)
	if button["action_id"] != "ap_action_complete" || button["url"] != "https://app.example/v1/actions/TOK" {
		t.Fatalf("button = %+v", button)
	}
	if workspace.calls != 0 {
		t.Fatal("a tenant Slack job went to the workspace webhook")
	}
	j := onlyTenantJob(t, store)
	if j.Status != StatusSent || strings.Contains(j.Message+j.Title+j.LastError, testSlackUser) || strings.Contains(j.Message, "TOK") {
		t.Fatalf("job = %+v", j)
	}
}

func TestTenantSlackUserIDIsReadAtSendTime(t *testing.T) {
	api := newFakeSlackAPI(t)
	dir := slackDirectory()
	d, out, _, _ := slackTenantSetup(t, api, &scriptedProvider{}, dir, nil)
	out.Enqueue(context.Background(), tenantMsg("n-1", ChannelSlack))
	dir.addr["acme|u1|slack"] = "U0NEWID99"
	d.RunOnce(context.Background())
	if calls := api.recorded(); len(calls) != 1 || calls[0].Body["channel"] != "U0NEWID99" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestTenantSlackJobWithoutAContactOrBotDiesWithoutRetry(t *testing.T) {
	t.Run("no slack contact", func(t *testing.T) {
		api := newFakeSlackAPI(t)
		d, out, store, _ := slackTenantSetup(t, api, &scriptedProvider{}, &fakeDirectory{addr: map[string]string{}}, nil)
		out.Enqueue(context.Background(), tenantMsg("n-1", ChannelSlack))
		d.RunOnce(context.Background())
		if j := onlyTenantJob(t, store); j.Status != StatusDead || j.Attempts != 1 || !strings.Contains(j.LastError, "person has no slack address") {
			t.Fatalf("job = %+v", j)
		}
		if len(api.recorded()) != 0 {
			t.Fatal("Slack was called without a user id")
		}
	})
	t.Run("bot not configured", func(t *testing.T) {
		workspace := &scriptedProvider{}
		d, out, store, _ := tenantSetup(workspace, slackDirectory())
		out.Enqueue(context.Background(), tenantMsg("n-1", ChannelSlack))
		d.RunOnce(context.Background())
		if j := onlyTenantJob(t, store); j.Status != StatusDead || !strings.Contains(j.LastError, "not configured") {
			t.Fatalf("job = %+v", j)
		}
		if workspace.calls != 0 {
			t.Fatal("the workspace webhook was used for a tenant job")
		}
	})
	t.Run("no directory", func(t *testing.T) {
		d := NewDispatcher(NewMemoryStore(), Targets{}, nil, nil)
		d.WithTenantSlack(&scriptedProvider{}, nil)
		_, err := d.tenantSlackRequest(context.Background(), Job{Channel: ChannelSlack})
		if !errors.Is(err, ErrPermanent) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestTenantSlackFailuresFollowTheOutcomeTable(t *testing.T) {
	t.Run("permanent error is dead and keeps only the code", func(t *testing.T) {
		api := newFakeSlackAPI(t)
		api.answer(200, `{"ok":false,"error":"user_not_found"}`)
		d, out, store, _ := slackTenantSetup(t, api, &scriptedProvider{}, slackDirectory(), nil)
		out.Enqueue(context.Background(), tenantMsg("n-1", ChannelSlack))
		d.RunOnce(context.Background())
		j := onlyTenantJob(t, store)
		if j.Status != StatusDead || j.Attempts != 1 || !strings.Contains(j.LastError, "user_not_found") {
			t.Fatalf("job = %+v", j)
		}
		for _, secret := range []string{testSlackToken, testSlackUser, "a@b.example"} {
			if strings.Contains(j.LastError, secret) {
				t.Fatalf("last_error leaks %q: %s", secret, j.LastError)
			}
		}
	})
	t.Run("server error retries with backoff then dies at the limit", func(t *testing.T) {
		api := newFakeSlackAPI(t)
		api.answer(503, `down`)
		d, out, store, clk := slackTenantSetup(t, api, &scriptedProvider{}, slackDirectory(), nil)
		out.Enqueue(context.Background(), tenantMsg("n-1", ChannelSlack))
		d.RunOnce(context.Background())
		if j := onlyTenantJob(t, store); j.Status != StatusPending || !j.NextAttemptAt.Equal(clk.t.Add(time.Minute)) {
			t.Fatalf("job = %+v", j)
		}
		for i := 0; i < 2; i++ {
			clk.t = clk.t.Add(time.Hour)
			d.RunOnce(context.Background())
		}
		if j := onlyTenantJob(t, store); j.Status != StatusDead || j.Attempts != 3 {
			t.Fatalf("job = %+v", j)
		}
	})
	t.Run("429 waits at least Retry-After", func(t *testing.T) {
		api := newFakeSlackAPI(t)
		api.answer(429, `{"ok":false,"error":"ratelimited"}`, "Retry-After", "300")
		d, out, store, clk := slackTenantSetup(t, api, &scriptedProvider{}, slackDirectory(), nil)
		out.Enqueue(context.Background(), tenantMsg("n-1", ChannelSlack))
		d.RunOnce(context.Background())
		if j := onlyTenantJob(t, store); j.Status != StatusPending || !j.NextAttemptAt.Equal(clk.t.Add(300*time.Second)) {
			t.Fatalf("job = %+v, want the retry 300s out", j)
		}
	})
	t.Run("a failed read of the links retries", func(t *testing.T) {
		api := newFakeSlackAPI(t)
		d, out, store, _ := slackTenantSetup(t, api, &scriptedProvider{}, slackDirectory(), &fakeLinker{err: errors.New("db down")})
		out.Enqueue(context.Background(), tenantMsg("n-1", ChannelSlack))
		d.RunOnce(context.Background())
		if j := onlyTenantJob(t, store); j.Status != StatusPending || len(api.recorded()) != 0 {
			t.Fatalf("job = %+v", j)
		}
	})
}

// Workspace Slack, tenant email and the daily cap are not touched by the bot.
func TestWorkspaceSlackAndTenantEmailAreUnchangedWithTheBotConfigured(t *testing.T) {
	api := newFakeSlackAPI(t)
	p := &scriptedProvider{}
	d, out, store, _ := slackTenantSetup(t, api, p, slackDirectory(), nil)
	// A workspace job on slack goes to the webhook target, as before.
	out.routes["standard"] = []string{ChannelSlack}
	if n, err := out.Enqueue(context.Background(), Message{EventID: "w-1", Class: "standard", Title: "t", Body: "b", Group: "g"}); err != nil || n != 1 {
		t.Fatalf("enqueue workspace = %d, %v", n, err)
	}
	if n, err := out.Enqueue(context.Background(), tenantMsg("n-2", ChannelEmail)); err != nil || n != 1 {
		t.Fatalf("enqueue tenant = %d, %v", n, err)
	}
	if n, err := d.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(api.recorded()) != 0 {
		t.Fatal("the Slack bot sent something that was not a tenant Slack job")
	}
	if len(p.reqs) != 2 {
		t.Fatalf("provider calls = %d", len(p.reqs))
	}
	var sawWebhook, sawEmail bool
	for _, r := range p.reqs {
		sawWebhook = sawWebhook || (len(r.SlackWebhookURLs) == 1 && len(r.SlackUserIDs) == 0)
		sawEmail = sawEmail || (len(r.EmailRecipients) == 1 && r.EmailRecipients[0] == "a@b.example")
	}
	if !sawWebhook || !sawEmail {
		t.Fatalf("requests = %+v", p.reqs)
	}
	_ = store
}

func TestCriticalJobsAreNeverQueuedForSlack(t *testing.T) {
	api := newFakeSlackAPI(t)
	d, out, store, _ := slackTenantSetup(t, api, &scriptedProvider{}, slackDirectory(), nil)
	m := tenantMsg("n-1", ChannelSlack, ChannelEmail)
	m.Class = "critical"
	if n, err := out.Enqueue(context.Background(), m); err != nil || n != 0 {
		t.Fatalf("a critical message was queued: %d, %v", n, err)
	}
	d.RunOnce(context.Background())
	if len(store.jobs) != 0 || len(api.recorded()) != 0 {
		t.Fatal("a critical event reached the queue or the bot through the dispatcher")
	}
}

// A Retry-After shorter than the dispatcher's own backoff must not shorten it.
func TestDispatcherRetryAfterCannotShortenBackoff(t *testing.T) {
	api := newFakeSlackAPI(t)
	api.answer(429, `{"ok":false,"error":"ratelimited"}`, "Retry-After", "1")
	d, out, store, clk := slackTenantSetup(t, api, &scriptedProvider{}, slackDirectory(), nil)
	out.Enqueue(context.Background(), tenantMsg("n-1", ChannelSlack))
	d.RunOnce(context.Background())
	if j := onlyTenantJob(t, store); j.Status != StatusPending || !j.NextAttemptAt.Equal(clk.t.Add(time.Minute)) {
		t.Fatalf("job = %+v, want the one-minute backoff, not 1s", j)
	}
}

// An absurd Retry-After is capped at the dispatcher's maximum backoff (one hour).
func TestDispatcherRetryAfterIsCapped(t *testing.T) {
	api := newFakeSlackAPI(t)
	api.answer(429, `{"ok":false,"error":"ratelimited"}`, "Retry-After", "999999")
	d, out, store, clk := slackTenantSetup(t, api, &scriptedProvider{}, slackDirectory(), nil)
	out.Enqueue(context.Background(), tenantMsg("n-1", ChannelSlack))
	d.RunOnce(context.Background())
	if j := onlyTenantJob(t, store); j.Status != StatusPending || !j.NextAttemptAt.Equal(clk.t.Add(maxBackoff)) {
		t.Fatalf("job = %+v, want the retry capped at %v", j, maxBackoff)
	}
}
