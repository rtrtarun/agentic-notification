package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/appnotify"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pipeline"
)

const (
	notifyAddr   = "ann@example.test"
	workspaceAdr = "ops@workspace.example"
	notifyTenant = "tenant_dev"
)

// fakeMail is an SMTP server that records every message and can refuse recipients.
type fakeMail struct {
	mu       sync.Mutex
	messages []mailMessage
	refuse   bool
	addr     string
}

type mailMessage struct {
	rcpts []string
	data  string
}

func newFakeMail(t *testing.T) *fakeMail {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeMail{addr: ln.Addr().String()}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return f
}

func (f *fakeMail) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	say := func(s string) { fmt.Fprintf(conn, "%s\r\n", s) }
	say("220 fake ESMTP")
	var cur mailMessage
	var body strings.Builder
	inData := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case inData && line == ".":
			inData = false
			cur.data = body.String()
			f.mu.Lock()
			f.messages = append(f.messages, cur)
			f.mu.Unlock()
			cur, body = mailMessage{}, strings.Builder{}
			say("250 queued")
		case inData:
			body.WriteString(line + "\n")
		case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
			say("250 fake")
		case strings.HasPrefix(line, "RCPT TO:"):
			rcpt := strings.Trim(strings.TrimPrefix(line, "RCPT TO:"), "<> ")
			f.mu.Lock()
			refuse := f.refuse
			f.mu.Unlock()
			if refuse {
				// Real servers quote the recipient; the service must not let that reach its logs.
				say("550 mailbox refused for " + rcpt)
				continue
			}
			cur.rcpts = append(cur.rcpts, rcpt)
			say("250 ok")
		case strings.HasPrefix(line, "DATA"):
			inData = true
			say("354 go ahead")
		case strings.HasPrefix(line, "QUIT"):
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func (f *fakeMail) sent() []mailMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mailMessage(nil), f.messages...)
}

func (f *fakeMail) setRefuse(v bool) {
	f.mu.Lock()
	f.refuse = v
	f.mu.Unlock()
}

// notifyEnv is a server with SMTP pointed at the fake, workspace channels configured (so a leak
// to them would show), and a recording model standing for Ollama.
type notifyEnv struct {
	s         *Server
	mail      *fakeMail
	modelHits *atomic.Int32
	logs      *bytes.Buffer
}

func newNotifyEnv(t *testing.T, mutate func(*config.Config)) *notifyEnv {
	t.Helper()
	mail := newFakeMail(t)
	hits := &atomic.Int32{}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(model.Close)
	host, port, _ := net.SplitHostPort(mail.addr)
	portNum, _ := strconv.Atoi(port)

	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.APIKey, cfg.AllowUnsignedWebhooks = testAPIKey, true
	cfg.AuthBootstrapEmail, cfg.AuthBootstrapPassword = adminEmail, adminPass
	cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPSender = host, portNum, "attention@example.test"
	cfg.DefaultNotifyEmail = workspaceAdr
	cfg.SlackWebhookURL = "https://hooks.slack.com/services/T000/B000/WORKSPACESECRET"
	cfg.StandardChannels = []string{"slack", "email"}
	cfg.AttentionClassify, cfg.AttentionProvider, cfg.OllamaURL = true, config.ProviderOllama, model.URL
	cfg.AttentionBudgetPerHour = 0
	if mutate != nil {
		mutate(cfg)
	}
	logs := &bytes.Buffer{}
	s, err := NewServer(context.Background(), cfg, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() { _ = s.closeAll() })
	return &notifyEnv{s: s, mail: mail, modelHits: hits, logs: logs}
}

func (e *notifyEnv) do(method, path, body string) *httptest.ResponseRecorder {
	return call(e.s, method, path, body, withBearer)
}

func (e *notifyEnv) mustOK(t *testing.T, method, path, body string, want int) {
	t.Helper()
	if rr := e.do(method, path, body); rr.Code != want {
		t.Fatalf("%s %s = %d %s", method, path, rr.Code, rr.Body.String())
	}
}

// setUpTaskify registers Taskify's three default rules and one contact for u1.
func (e *notifyEnv) setUpTaskify(t *testing.T) {
	t.Helper()
	for _, rule := range taskifyDefaultRules {
		e.mustOK(t, http.MethodPost, "/v1/rules", rule, http.StatusCreated)
	}
	e.mustOK(t, http.MethodPut, "/v1/tenants/"+notifyTenant+"/users/u1/contact", `{"email":"`+notifyAddr+`"}`, http.StatusOK)
}

type notifyAnswer struct {
	ID             string `json:"id"`
	Duplicate      bool   `json:"duplicate"`
	AttentionClass string `json:"attentionClass"`
	DecisionStatus string `json:"decisionStatus"`
}

// notifyBody is Taskify's domain.Notification as JSON: priorityHint is always present.
func notifyBody(key, eventType string, mutate func(map[string]any)) string {
	m := map[string]any{
		"idempotencyKey": key, "tenantId": notifyTenant, "userId": "u1", "source": "taskify", "eventType": eventType,
		"title": "Task " + key, "body": "Body for " + key, "priorityHint": "",
		"payload": map[string]any{"taskId": key, "workspaceId": "ws-1", "priority": "p2_high", "status": "todo", "labels": []any{}},
	}
	if mutate != nil {
		mutate(m)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func payloadOf(m map[string]any) map[string]any { return m["payload"].(map[string]any) }

func (e *notifyEnv) notify(t *testing.T, body string, wantStatus int) notifyAnswer {
	t.Helper()
	rr := e.do(http.MethodPost, "/v1/notify", body)
	if rr.Code != wantStatus {
		t.Fatalf("POST /v1/notify = %d %s, want %d", rr.Code, rr.Body.String(), wantStatus)
	}
	var out notifyAnswer
	if wantStatus < 300 {
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", rr.Body.String(), err)
		}
	}
	return out
}

// ---- statuses ----

func TestV1NotifyStatuses(t *testing.T) {
	e := newNotifyEnv(t, func(c *config.Config) { c.MaxBodyBytes = 4096 })
	e.setUpTaskify(t)

	first := e.notify(t, notifyBody("k1", "task.assigned", nil), http.StatusAccepted)
	if first.Duplicate || !strings.HasPrefix(first.ID, "n-") || first.AttentionClass != "standard" || first.DecisionStatus != "queued" {
		t.Fatalf("202 = %+v", first)
	}
	// Both auth headers.
	rr := call(e.s, http.MethodPost, "/v1/notify", notifyBody("k2", "task.assigned", nil), withKey)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("X-API-Key = %d", rr.Code)
	}
	// A repeat, even with a different body, is 200 with the stored values.
	again := e.notify(t, notifyBody("k1", "task.assigned", func(m map[string]any) { m["title"], m["body"] = "Different", "Different" }), http.StatusOK)
	if !again.Duplicate || again.ID != first.ID || again.AttentionClass != "standard" || again.DecisionStatus != "queued" {
		t.Fatalf("200 = %+v", again)
	}

	if rr := e.do(http.MethodGet, "/v1/notify", ""); rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET = %d", rr.Code)
	}
	if rr := call(e.s, http.MethodPost, "/v1/notify", notifyBody("k3", "x", nil), nil); rr.Code != http.StatusUnauthorized {
		t.Errorf("no key = %d", rr.Code)
	}
	wrong := func(r *http.Request) { r.Header.Set("Authorization", "Bearer nope") }
	if rr := call(e.s, http.MethodPost, "/v1/notify", notifyBody("k3", "x", nil), wrong); rr.Code != http.StatusUnauthorized {
		t.Errorf("wrong key = %d", rr.Code)
	}
	basic := func(r *http.Request) { r.Header.Set("Authorization", "Basic "+testAPIKey) }
	if rr := call(e.s, http.MethodPost, "/v1/notify", notifyBody("k3", "x", nil), basic); rr.Code != http.StatusUnauthorized {
		t.Errorf("wrong scheme = %d", rr.Code)
	}
	se := signIn(t, e.s, adminEmail, adminPass)
	if rr := call(e.s, http.MethodPost, "/v1/notify", notifyBody("k3", "x", nil), se.apply(true)); rr.Code != http.StatusUnauthorized {
		t.Errorf("a session = %d, want 401", rr.Code)
	}
	huge := notifyBody("k4", "task.assigned", func(m map[string]any) { m["body"] = strings.Repeat("a", 5000) })
	if rr := e.do(http.MethodPost, "/v1/notify", huge); rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized = %d", rr.Code)
	}
}

func TestV1NotifyRefusalsNameTheFieldAndStoreNothing(t *testing.T) {
	e := newNotifyEnv(t, nil)
	e.setUpTaskify(t)
	cases := map[string]struct{ body, field string }{
		"not json":          {`nope`, "invalid request payload"},
		"empty body":        {``, "invalid request payload"},
		"unknown key":       {`{"tenantId":"t","extra":1}`, "unknown field"},
		"title not string":  {notifyBody("a", "x", func(m map[string]any) { m["title"] = 5 }), "title"},
		"payload not obj":   {notifyBody("a", "x", func(m map[string]any) { m["payload"] = "x" }), "payload"},
		"channels not list": {notifyBody("a", "x", func(m map[string]any) { m["channels"] = "email" }), "channels"},
		"default tenant":    {notifyBody("a", "x", func(m map[string]any) { m["tenantId"] = "DEFAULT" }), "tenantId"},
		"no user":           {notifyBody("a", "x", func(m map[string]any) { m["userId"] = "" }), "userId"},
		"no key":            {notifyBody("", "x", nil), "idempotencyKey"},
		"no event type":     {notifyBody("a", "", nil), "eventType"},
		"no body":           {notifyBody("a", "x", func(m map[string]any) { m["body"] = "" }), "body"},
		"title line break":  {notifyBody("a", "x", func(m map[string]any) { m["title"] = "one\ntwo" }), "title"},
		"bad channel":       {notifyBody("a", "x", func(m map[string]any) { m["channels"] = []string{"sms"} }), "channels"},
		"bad hint":          {notifyBody("a", "x", func(m map[string]any) { m["priorityHint"] = "urgent" }), "priorityHint"},
		"bypass not bool":   {notifyBody("a", "x", func(m map[string]any) { payloadOf(m)["bypassDigest"] = "yes" }), "bypassDigest"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			rr := e.do(http.MethodPost, "/v1/notify", c.body)
			if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), c.field) {
				t.Fatalf("= %d %s, want 400 naming %q", rr.Code, rr.Body.String(), c.field)
			}
			if strings.Contains(rr.Body.String(), "one\\ntwo") {
				t.Error("the error echoed the value")
			}
		})
	}
	if list := decode[struct{ Deliveries []any }](t, e.do(http.MethodGet, "/api/deliveries", "")); len(list.Deliveries) != 0 {
		t.Error("a refused request queued something")
	}
	// Nothing was stored: the same key is accepted as new.
	if got := e.notify(t, notifyBody("a", "task.assigned", nil), http.StatusAccepted); got.Duplicate {
		t.Fatal("a refused request was remembered")
	}
}

// failingPipeline stands for a store outage.
type failingPipeline struct{ err error }

func (f failingPipeline) Handle(context.Context, event.Event) (event.Event, error) {
	return event.Event{}, f.err
}

func TestV1NotifyFailureIs503WithRetryAfterAndNoDetail(t *testing.T) {
	e := newNotifyEnv(t, nil)
	e.s.appNotify = appnotify.NewService(failingPipeline{fmt.Errorf("check duplicate delivery: dial tcp db.internal:5432 for %s", notifyAddr)}, nil)
	rr := e.do(http.MethodPost, "/v1/notify", notifyBody("k1", "task.assigned", nil))
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "5" {
		t.Fatalf("= %d retry-after %q", rr.Code, rr.Header().Get("Retry-After"))
	}
	if strings.Contains(rr.Body.String(), "db.internal") || strings.Contains(rr.Body.String(), notifyAddr) {
		t.Errorf("the answer leaks the cause: %s", rr.Body.String())
	}
	if strings.Contains(e.logs.String(), notifyAddr) || !strings.Contains(e.logs.String(), "tenant notify failed") {
		t.Errorf("logs: %s", e.logs.String())
	}
	// A cancelled request while waiting on the key lock is a 503 too.
	e.s.appNotify = appnotify.NewService(failingPipeline{context.Canceled}, nil)
	if rr := e.do(http.MethodPost, "/v1/notify", notifyBody("k2", "x", nil)); rr.Code != http.StatusServiceUnavailable {
		t.Errorf("= %d", rr.Code)
	}
}

// ---- Taskify's flow end to end, in memory ----

func TestV1NotifyTaskifyFlowEndToEnd(t *testing.T) {
	e := newNotifyEnv(t, nil)
	e.setUpTaskify(t)

	// p1_critical: critical rule, delivered inline, never queued.
	crit := e.notify(t, notifyBody("p1", "task.updated", func(m map[string]any) {
		payloadOf(m)["priority"], payloadOf(m)["bypassDigest"] = "p1_critical", true
		m["priorityHint"], m["channels"] = "critical", []string{"slack", "email", "in_app"}
	}), http.StatusAccepted)
	if crit.AttentionClass != "critical" || crit.DecisionStatus != "sent" {
		t.Fatalf("p1 = %+v", crit)
	}
	if msgs := e.mail.sent(); len(msgs) != 1 || strings.Join(msgs[0].rcpts, ",") != notifyAddr || !strings.Contains(msgs[0].data, "Task p1") {
		t.Fatalf("critical mail = %+v", msgs)
	}

	// task.assigned: queued, then delivered by the dispatcher to the address read at send time.
	assigned := e.notify(t, notifyBody("a1", "task.assigned", nil), http.StatusAccepted)
	if assigned.AttentionClass != "standard" || assigned.DecisionStatus != "queued" {
		t.Fatalf("assigned = %+v", assigned)
	}
	if len(e.mail.sent()) != 1 {
		t.Fatal("a queued event must not be sent before the dispatcher runs")
	}
	// The person changes their address after the message was queued: the new one is used.
	const moved = "ann.new@example.test"
	e.mustOK(t, http.MethodPut, "/v1/tenants/"+notifyTenant+"/users/u1/contact", `{"email":"`+moved+`"}`, http.StatusOK)
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d %v", n, err)
	}
	msgs := e.mail.sent()
	if len(msgs) != 2 || strings.Join(msgs[1].rcpts, ",") != moved || strings.Contains(msgs[1].data, workspaceAdr) {
		t.Fatalf("queued mail = %+v", msgs)
	}

	// p4_low: the digest-only rule holds it. Mention with in_app only: sent in-app.
	low := e.notify(t, notifyBody("l1", "task.updated", func(m map[string]any) { payloadOf(m)["priority"] = "p4_low" }), http.StatusAccepted)
	if low.DecisionStatus != "digest" {
		t.Fatalf("p4_low = %+v", low)
	}
	mention := e.notify(t, notifyBody("m1", "task.comment_added", func(m map[string]any) {
		payloadOf(m)["isMentioned"] = true
		m["channels"] = []string{"in_app"}
	}), http.StatusAccepted)
	if mention.AttentionClass != "standard" || mention.DecisionStatus != "sent" {
		t.Fatalf("mention = %+v", mention)
	}

	// Repeats are duplicates carrying the stored values.
	if dup := e.notify(t, notifyBody("p1", "task.updated", nil), http.StatusOK); !dup.Duplicate || dup.AttentionClass != "critical" || dup.DecisionStatus != "sent" {
		t.Fatalf("duplicate = %+v", dup)
	}
	if dup := e.notify(t, notifyBody("l1", "task.updated", nil), http.StatusOK); dup.DecisionStatus != "digest" {
		t.Fatalf("duplicate = %+v", dup)
	}

	// The console sees none of it.
	if ev := decode[struct{ Events []json.RawMessage }](t, e.do(http.MethodGet, "/events", "")); len(ev.Events) != 0 {
		t.Errorf("/events shows %d tenant events", len(ev.Events))
	}
	if d := decode[deliveriesBody](t, e.do(http.MethodGet, "/api/deliveries", "")); len(d.Deliveries) != 0 || len(d.Counts) != 0 {
		t.Errorf("/api/deliveries shows tenant jobs: %+v", d)
	}
	if e.modelHits.Load() != 0 {
		t.Errorf("the configured model was called %d times for tenant events", e.modelHits.Load())
	}
	// No personal data in any log line.
	for _, secret := range []string{notifyAddr, moved, "u1", notifyTenant, "Task p1", "Body for"} {
		if strings.Contains(e.logs.String(), secret) {
			t.Errorf("logs contain %q", secret)
		}
	}
}

// ---- the sacred invariant over HTTP ----

func TestV1NotifyCriticalBypassesEverything(t *testing.T) {
	e := newNotifyEnv(t, func(c *config.Config) {
		c.AttentionBudgetPerHour = 1 // one interruption an hour
		c.AttentionAsync = true      // the worker would decide non-critical events later
	})
	e.setUpTaskify(t)
	// Mute everything for this person and put them in quiet hours right now.
	now := time.Now().UTC()
	quiet := fmt.Sprintf(`{"quietHours":{"start":%q,"end":%q,"timezone":"UTC"},"mutedEventTypes":["*"]}`,
		now.Add(-time.Hour).Format("15:04"), now.Add(time.Hour).Format("15:04"))
	e.mustOK(t, http.MethodPut, "/v1/tenants/"+notifyTenant+"/users/u1/preferences", quiet, http.StatusOK)

	// Spend the budget and leave an identical earlier event (same type, subject, title and body).
	earlier := func(m map[string]any) { m["title"], m["body"] = "Server on fire", "Pager says so" }
	e.notify(t, notifyBody("earlier", "task.updated", earlier), http.StatusAccepted)

	crit := e.notify(t, notifyBody("fire", "task.updated", func(m map[string]any) {
		earlier(m)
		payloadOf(m)["taskId"] = "earlier"
		payloadOf(m)["priority"], payloadOf(m)["bypassDigest"] = "p1_critical", false
		m["channels"] = []string{"digest"}
	}), http.StatusAccepted)
	if crit.AttentionClass != "critical" || crit.DecisionStatus != "sent" {
		t.Fatalf("critical = %+v", crit)
	}
	msgs := e.mail.sent()
	if len(msgs) != 1 || strings.Join(msgs[0].rcpts, ",") != notifyAddr {
		t.Fatalf("inline mail = %+v: want exactly one, to the person's own address", msgs)
	}
	if strings.Contains(msgs[0].data, workspaceAdr) {
		t.Error("the workspace's address was on the message")
	}
	if e.modelHits.Load() != 0 {
		t.Errorf("the model was called %d times", e.modelHits.Load())
	}
	// A repeat answers with the stored decision: not merged, still critical.
	if dup := e.notify(t, notifyBody("fire", "task.updated", nil), http.StatusOK); dup.AttentionClass != "critical" || dup.DecisionStatus != "sent" {
		t.Fatalf("repeat = %+v", dup)
	}
	if len(e.mail.sent()) != 1 {
		t.Fatal("a repeated critical request must not send again")
	}
}

func TestV1NotifyCriticalSendFailureIs503AndTheRetryDelivers(t *testing.T) {
	e := newNotifyEnv(t, nil)
	e.setUpTaskify(t)
	crit := notifyBody("fire", "task.updated", func(m map[string]any) { payloadOf(m)["priority"] = "p1_critical" })

	e.mail.setRefuse(true)
	rr := e.do(http.MethodPost, "/v1/notify", crit)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "5" {
		t.Fatalf("= %d retry-after %q %s", rr.Code, rr.Header().Get("Retry-After"), rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), notifyAddr) || strings.Contains(e.logs.String(), notifyAddr) {
		t.Errorf("the address leaked:\nresponse %s\nlogs %s", rr.Body.String(), e.logs.String())
	}
	if len(e.mail.sent()) != 0 {
		t.Fatal("nothing was delivered")
	}
	e.mail.setRefuse(false)
	got := e.notify(t, crit, http.StatusAccepted)
	if got.Duplicate || got.AttentionClass != "critical" || got.DecisionStatus != "sent" || len(e.mail.sent()) != 1 {
		t.Fatalf("retry = %+v, %d mails: a failed critical event must not be remembered", got, len(e.mail.sent()))
	}
}

func TestV1NotifyCriticalWithoutAContactIsInAppOnly(t *testing.T) {
	e := newNotifyEnv(t, nil)
	for _, rule := range taskifyDefaultRules {
		e.mustOK(t, http.MethodPost, "/v1/rules", rule, http.StatusCreated)
	}
	got := e.notify(t, notifyBody("fire", "task.updated", func(m map[string]any) { payloadOf(m)["priority"] = "p1_critical" }), http.StatusAccepted)
	if got.AttentionClass != "critical" || got.DecisionStatus != "sent" || len(e.mail.sent()) != 0 {
		t.Fatalf("%+v, %d mails: with no address nothing may go to the workspace's channels either", got, len(e.mail.sent()))
	}
}

// ---- tenants and people stay apart ----

func TestV1NotifyTenantsAndPeopleAreIndependent(t *testing.T) {
	e := newNotifyEnv(t, func(c *config.Config) { c.AttentionBudgetPerHour = 1 })
	e.setUpTaskify(t)
	e.mustOK(t, http.MethodPut, "/v1/tenants/"+notifyTenant+"/users/u2/contact", `{"email":"bob@example.test"}`, http.StatusOK)
	e.mustOK(t, http.MethodPut, "/v1/tenants/other/users/u1/contact", `{"email":"carol@example.test"}`, http.StatusOK)

	for _, rule := range []string{taskifyDefaultRules[1]} {
		e.mustOK(t, http.MethodPost, "/v1/rules", strings.ReplaceAll(rule, notifyTenant, "other"), http.StatusCreated)
	}
	other := func(m map[string]any) { m["tenantId"] = "other" }
	user2 := func(m map[string]any) { m["userId"] = "u2" }

	// The same key in two tenants is two events.
	a := e.notify(t, notifyBody("same", "task.assigned", nil), http.StatusAccepted)
	b := e.notify(t, notifyBody("same", "task.assigned", other), http.StatusAccepted)
	if a.ID == b.ID || b.Duplicate {
		t.Fatalf("ids = %s %s", a.ID, b.ID)
	}
	// One person's budget is not another's: u1 has used the hour's single interruption.
	second := e.notify(t, notifyBody("s2", "task.assigned", func(m map[string]any) { payloadOf(m)["taskId"] = "other-task" }), http.StatusAccepted)
	if second.DecisionStatus != "budget_exceeded" {
		t.Fatalf("u1 second = %+v", second)
	}
	if third := e.notify(t, notifyBody("s3", "task.assigned", user2), http.StatusAccepted); third.DecisionStatus != "queued" {
		t.Fatalf("u2 first = %+v: the budget must be per person", third)
	}
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 3 {
		t.Fatalf("RunOnce = %d %v", n, err)
	}
	var to []string
	for _, m := range e.mail.sent() {
		to = append(to, strings.Join(m.rcpts, ","))
	}
	if got := strings.Join(sortedCopy(to), " "); got != "ann@example.test bob@example.test carol@example.test" {
		t.Fatalf("recipients = %v", to)
	}
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// ---- observability ----

func TestV1NotifyRouteLabelAndAccessLog(t *testing.T) {
	if routeLabel("/v1/notify") != "/v1/notify" || logPath("/v1/notify") != "/v1/notify" {
		t.Fatal("/v1/notify must be its own route label")
	}
	e := newNotifyEnv(t, nil)
	e.setUpTaskify(t)
	e.notify(t, notifyBody("k1", "task.assigned", func(m map[string]any) { m["userId"] = "secret.user@example.test" }), http.StatusAccepted)
	metrics := call(e.s, http.MethodGet, "/metrics", "", withKey).Body.String()
	if !strings.Contains(metrics, `/v1/notify`) {
		t.Errorf("no /v1/notify series in the metrics")
	}
	for _, secret := range []string{"secret.user", notifyTenant, "Body for"} {
		if strings.Contains(metrics, secret) || strings.Contains(e.logs.String(), secret) {
			t.Errorf("%q reached the metrics or the logs", secret)
		}
	}
}

// The pipeline is built with tenants on: a wiring regression would make every call 503.
func TestServerWiresTenantEventsIntoThePipeline(t *testing.T) {
	e := newNotifyEnv(t, nil)
	if e.s.appNotify == nil {
		t.Fatal("appNotify not wired")
	}
	out, err := e.s.eventPipeline.Handle(context.Background(), event.Event{
		ID: "n-wired", Source: "taskify", EventType: "x", TenantID: "acme", RecipientID: "u1", Title: "t", Body: "b", Payload: map[string]any{},
	})
	if err != nil || out.DecisionState == nil {
		t.Fatalf("Handle = %v", err)
	}
	if _, err := e.s.eventPipeline.Handle(context.Background(), event.Event{
		ID: "n-wired", Source: "taskify", EventType: "x", TenantID: "acme", RecipientID: "u1", Payload: map[string]any{},
	}); !errors.Is(err, pipeline.ErrDuplicateDelivery) {
		t.Fatalf("second Handle = %v", err)
	}
}
