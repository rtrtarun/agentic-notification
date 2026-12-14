package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/config"
)

const (
	dmToken = "xoxb-server-test-secret-token"
	dmUser  = "U0ANN0001"
)

// fakeSlackServer is a Slack Web API: it records chat.postMessage bodies and can be told to block.
type fakeSlackServer struct {
	srv     *httptest.Server
	mu      sync.Mutex
	bodies  []map[string]any
	auths   []string
	release chan struct{} // when set, answers wait for it
	status  int
	reply   string
}

func newFakeSlackServer(t *testing.T) *fakeSlackServer {
	t.Helper()
	f := &fakeSlackServer{status: 200, reply: `{"ok":true}`}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		release, status, reply := f.release, f.status, f.reply
		f.mu.Unlock()
		if release != nil {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSlackServer) received() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.bodies...)
}

func slackConfig(f *fakeSlackServer) func(*config.Config) {
	return func(c *config.Config) {
		actionConfig(c)
		c.SlackBotToken, c.SlackAPIURL = dmToken, f.srv.URL
	}
}

// setUpSlackPerson registers Taskify's rules and a contact with an email and a Slack user id.
func (e *notifyEnv) setUpSlackPerson(t *testing.T) {
	t.Helper()
	e.setUpTaskify(t)
	e.mustOK(t, http.MethodPut, "/v1/tenants/"+notifyTenant+"/users/u1/contact",
		`{"email":"`+notifyAddr+`","slackUserId":"`+dmUser+`"}`, http.StatusOK)
}

// dmBody is a standard notification with actions whose event type no Taskify rule narrows, so
// every channel the person can be reached on is allowed.
func dmBody(key string) string {
	return clickBody(key, func(m map[string]any) { m["eventType"] = "task.updated" })
}

func buttonsOf(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	blocks, _ := body["blocks"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("blocks = %+v", body["blocks"])
	}
	var out []map[string]any
	for _, el := range blocks[1].(map[string]any)["elements"].([]any) {
		out = append(out, el.(map[string]any))
	}
	return out
}

// A standard event is queued for email and Slack; the dispatcher sends both. The DM goes to the
// contact's Slack user id with one button per action, each with an action_id, and the same links
// as the email. The token is nowhere in the logs.
func TestStandardTenantEventIsDirectMessagedOnSlackWithTheSameLinks(t *testing.T) {
	slack := newFakeSlackServer(t)
	e := newNotifyEnv(t, slackConfig(slack))
	e.setUpSlackPerson(t)

	got := e.notify(t, dmBody("dm-1"), http.StatusAccepted)
	if got.DecisionStatus != "queued" || got.AttentionClass != "standard" {
		t.Fatalf("notify = %+v", got)
	}
	if len(slack.received()) != 0 {
		t.Fatal("a queued event was sent inline")
	}
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v; want the email and the Slack job", n, err)
	}
	msgs := e.mail.sent()
	if len(msgs) != 1 {
		t.Fatalf("mail = %d", len(msgs))
	}
	_, emailLinksSent := emailLinks(t, msgs[0].data)

	dms := slack.received()
	if len(dms) != 1 || dms[0]["channel"] != dmUser || dms[0]["unfurl_links"] != false {
		t.Fatalf("slack = %+v", dms)
	}
	buttons := buttonsOf(t, dms[0])
	if len(buttons) != 3 {
		t.Fatalf("buttons = %+v", buttons)
	}
	for i, key := range []string{"complete", "snooze_2h", "view"} {
		if buttons[i]["action_id"] != "ap_action_"+key || buttons[i]["url"] != emailLinksSent[i] {
			t.Fatalf("button %d = %+v, email link %q", i, buttons[i], emailLinksSent[i])
		}
	}
	if buttons[0]["text"].(map[string]any)["text"] != "Finish it" {
		t.Errorf("label = %+v", buttons[0]["text"])
	}
	slack.mu.Lock()
	auth := slack.auths[0]
	slack.mu.Unlock()
	if auth != "Bearer "+dmToken {
		t.Errorf("auth header = %q", auth)
	}
	assertNoSecrets(t, e, dmToken, dmUser, strings.TrimPrefix(linkPathOf(t, emailLinksSent[0]), "/v1/actions/"))

	// The Slack job is stored without the user id or the links, and was sent.
	jobs, _ := e.s.deliveryStore.List(context.Background(), 10)
	if len(jobs) != 0 {
		t.Fatalf("the console list must not hold tenant jobs: %+v", jobs)
	}
}

func assertNoSecrets(t *testing.T, e *notifyEnv, secrets ...string) {
	t.Helper()
	logs := e.logs.String()
	for _, s := range secrets {
		if s != "" && strings.Contains(logs, s) {
			t.Errorf("logs leak %q", s)
		}
	}
}

// A permanent Slack error dead-letters the Slack job only; the email goes out. The code is kept,
// the token and the user id are not.
func TestSlackPermanentErrorKillsOnlyTheSlackJob(t *testing.T) {
	slack := newFakeSlackServer(t)
	slack.reply = `{"ok":false,"error":"channel_not_found"}`
	e := newNotifyEnv(t, slackConfig(slack))
	e.setUpSlackPerson(t)
	e.notify(t, dmBody("dm-2"), http.StatusAccepted)
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(e.mail.sent()) != 1 {
		t.Fatal("the email did not go out")
	}
	if jobs := peekTenantJobs(t, e, 100*time.Hour); len(jobs) != 0 {
		t.Fatalf("a permanent failure left a job to retry: %+v", jobs)
	}
	assertNoSecrets(t, e, dmToken, dmUser)
	if !strings.Contains(e.logs.String(), "channel_not_found") {
		t.Error("the Slack error code is not in the dead-letter log")
	}
}

// Without SLACK_BOT_TOKEN the channel is off: nothing is queued for Slack, the email is as before.
func TestNoSlackBotMeansEmailOnly(t *testing.T) {
	e := newNotifyEnv(t, actionConfig)
	e.setUpSlackPerson(t)
	if !strings.Contains(e.logs.String(), "SLACK_BOT_TOKEN is unset") {
		t.Error("startup did not say Slack direct messages are disabled")
	}
	e.notify(t, dmBody("dm-3"), http.StatusAccepted)
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v; want the email only", n, err)
	}
	if len(e.mail.sent()) != 1 {
		t.Fatal("the email did not go out")
	}
}

// Tenant Slack DMs never show in the console's channel list, with or without the bot.
func TestChannelsListIsTheSameWithTheSlackBot(t *testing.T) {
	list := func(cfg func(*config.Config)) string {
		e := newNotifyEnv(t, cfg)
		rr := inboxCall(e.s, http.MethodGet, "/api/channels", "")
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /api/channels = %d", rr.Code)
		}
		return rr.Body.String()
	}
	slack := newFakeSlackServer(t)
	with, without := list(slackConfig(slack)), list(actionConfig)
	if with != without {
		t.Fatalf("the channel list changed with the bot:\n%s\n%s", with, without)
	}
	if strings.Contains(with, dmToken) {
		t.Fatal("the token is in the channel list")
	}
}

// ---- the sacred invariant: critical is inline, and Slack can never get in its way ----

func criticalDMBody(key string) string {
	return clickBody(key, func(m map[string]any) {
		m["channels"] = []any{"digest"}
		payloadOf(m)["priority"] = "p1_critical"
	})
}

func TestCriticalTenantEventIsEmailedInlineAndDirectMessaged(t *testing.T) {
	slack := newFakeSlackServer(t)
	e := newNotifyEnv(t, slackConfig(slack))
	e.setUpSlackPerson(t)
	got := e.notify(t, criticalDMBody("fire-1"), http.StatusAccepted)
	e.s.eventPipeline.WaitBackground()
	if got.AttentionClass != "critical" || got.DecisionStatus != "sent" || len(e.mail.sent()) != 1 {
		t.Fatalf("critical = %+v, mail = %d", got, len(e.mail.sent()))
	}
	dms := slack.received()
	if len(dms) != 1 || dms[0]["channel"] != dmUser || len(buttonsOf(t, dms[0])) != 3 {
		t.Fatalf("slack = %+v", dms)
	}
	if jobs := peekTenantJobs(t, e, 100*time.Hour); len(jobs) != 0 {
		t.Fatalf("a critical event was queued: %+v", jobs)
	}
	if e.modelHits.Load() != 0 {
		t.Error("a critical event reached the model")
	}
	assertNoSecrets(t, e, dmToken, dmUser)
}

// A Slack API that never answers must not delay, block or fail a critical event.
func TestCriticalTenantEventIsNotDelayedByASlackApiThatHangs(t *testing.T) {
	slack := newFakeSlackServer(t)
	slack.release = make(chan struct{})
	e := newNotifyEnv(t, slackConfig(slack))
	e.setUpSlackPerson(t)

	start := time.Now()
	got := e.notify(t, criticalDMBody("fire-2"), http.StatusAccepted)
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("/v1/notify took %v with Slack hanging", took)
	}
	if got.DecisionStatus != "sent" || len(e.mail.sent()) != 1 {
		t.Fatalf("critical = %+v, mail = %d", got, len(e.mail.sent()))
	}
	close(slack.release)
	e.s.eventPipeline.WaitBackground()
}

// A Slack API that fails (or is unreachable) never fails the critical event.
func TestCriticalTenantEventIsDeliveredWhenSlackFailsOrIsDown(t *testing.T) {
	t.Run("rejects the message", func(t *testing.T) {
		slack := newFakeSlackServer(t)
		slack.reply = `{"ok":false,"error":"invalid_auth"}`
		e := newNotifyEnv(t, slackConfig(slack))
		e.setUpSlackPerson(t)
		got := e.notify(t, criticalDMBody("fire-3"), http.StatusAccepted)
		e.s.eventPipeline.WaitBackground()
		if got.DecisionStatus != "sent" || len(e.mail.sent()) != 1 || len(slack.received()) != 1 {
			t.Fatalf("critical = %+v, mail = %d", got, len(e.mail.sent()))
		}
		assertNoSecrets(t, e, dmToken, dmUser)
	})
	t.Run("unreachable", func(t *testing.T) {
		slack := newFakeSlackServer(t)
		cfg := slackConfig(slack)
		slack.srv.Close()
		e := newNotifyEnv(t, cfg)
		e.setUpSlackPerson(t)
		got := e.notify(t, criticalDMBody("fire-4"), http.StatusAccepted)
		e.s.eventPipeline.WaitBackground()
		if got.DecisionStatus != "sent" || len(e.mail.sent()) != 1 {
			t.Fatalf("critical = %+v, mail = %d", got, len(e.mail.sent()))
		}
		assertNoSecrets(t, e, dmToken, dmUser)
	})
}
