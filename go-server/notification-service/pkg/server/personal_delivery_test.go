package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/delivery"
)

const (
	personEmail = "alice@corp.com"
	personSlack = "U0ALICE01"
)

// personalSlack answers users.lookupByEmail and chat.postMessage. It records each recipient.
type personalSlack struct {
	srv      *httptest.Server
	mu       sync.Mutex
	messaged []string
}

func newPersonalSlack(t *testing.T) *personalSlack {
	t.Helper()
	f := &personalSlack{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users.lookupByEmail" {
			if r.PostFormValue("email") == personEmail {
				_, _ = io.WriteString(w, `{"ok":true,"user":{"id":"`+personSlack+`"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ok":false,"error":"users_not_found"}`)
			return
		}
		var body struct {
			Channel string `json:"channel"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.messaged = append(f.messaged, body.Channel)
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *personalSlack) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.messaged...)
}

func personalEnv(t *testing.T, slack *personalSlack, on bool) (*notifyEnv, session) {
	t.Helper()
	e := newNotifyEnv(t, func(c *config.Config) {
		c.PersonalDelivery = on
		c.SlackWebhookURL = ""
		c.SlackBotToken, c.SlackAPIURL = dmToken, slack.srv.URL
	})
	person := addMember(t, e.s, personEmail)
	e.logs.Reset()
	return e, person
}

// With the switch on, a test reaches the person by email and by Slack. No job and no log holds an
// address. The service delivers a critical event from the same time inline.
func TestPersonalDeliveryTestReachesThePersonAndLeavesCriticalInline(t *testing.T) {
	slack := newPersonalSlack(t)
	e, person := personalEnv(t, slack, true)
	e.setUpTaskify(t)

	got := call(e.s, http.MethodGet, "/api/me/delivery", "", person.apply(false))
	want := `{"enabled":true,"channels":{"email":{"reachable":true,"address":"a***@corp.com"},"slack":{"reachable":true}}}`
	if got.Code != http.StatusOK || strings.TrimSpace(got.Body.String()) != want {
		t.Fatalf("delivery = %d %s", got.Code, got.Body.String())
	}
	before := call(e.s, http.MethodGet, "/events", "", withKey).Body.String()
	sent := call(e.s, http.MethodPost, "/api/me/delivery/test", "", person.apply(true))
	if sent.Code != http.StatusAccepted || strings.TrimSpace(sent.Body.String()) != `{"queued":["email","slack"],"unreachable":[]}` {
		t.Fatalf("test = %d %s", sent.Code, sent.Body.String())
	}
	if after := call(e.s, http.MethodGet, "/events", "", withKey).Body.String(); after != before {
		t.Fatalf("a test send wrote an event: %s", after)
	}
	if again := call(e.s, http.MethodPost, "/api/me/delivery/test", "{}", person.apply(true)); again.Code != http.StatusTooManyRequests || again.Header().Get("Retry-After") == "" {
		t.Fatalf("second test = %d %s", again.Code, again.Body.String())
	}

	critical := e.notify(t, criticalBody("fire-personal"), http.StatusAccepted)
	if critical.AttentionClass != "critical" || critical.DecisionStatus != "sent" || len(e.mail.sent()) != 1 {
		t.Fatalf("critical = %+v, mail = %d; want it sent inline before the dispatcher ran", critical, len(e.mail.sent()))
	}

	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	mails := e.mail.sent()
	if len(mails) != 2 || len(mails[1].rcpts) != 1 || mails[1].rcpts[0] != personEmail {
		t.Fatalf("mail = %+v", mails)
	}
	if dms := slack.sent(); len(dms) == 0 || dms[len(dms)-1] != personSlack {
		t.Fatalf("slack = %v", dms)
	}
	jobs, err := e.s.deliveryStore.List(context.Background(), 0)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
	stored := call(e.s, http.MethodGet, "/api/deliveries", "", withKey).Body.String()
	for _, secret := range []string{personEmail, personSlack} {
		for _, j := range jobs {
			if strings.Contains(j.Title+j.Message+j.EventID+j.LastError, secret) {
				t.Errorf("job holds %q: %+v", secret, j)
			}
		}
		if strings.Contains(e.logs.String(), secret) || strings.Contains(stored, secret) {
			t.Errorf("%q is in the logs or the delivery list", secret)
		}
	}
}

func TestPersonalDeliveryOffCreatesNothing(t *testing.T) {
	e, person := personalEnv(t, newPersonalSlack(t), false)
	if got := call(e.s, http.MethodGet, "/api/me/delivery", "", person.apply(false)); !strings.Contains(got.Body.String(), `"enabled":false`) {
		t.Fatalf("delivery = %d %s", got.Code, got.Body.String())
	}
	rr := call(e.s, http.MethodPost, "/api/me/delivery/test", "", person.apply(true))
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "personal delivery is off") {
		t.Fatalf("test = %d %s", rr.Code, rr.Body.String())
	}
	if jobs, err := e.s.deliveryStore.List(context.Background(), 0); err != nil || len(jobs) != 0 {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
}

func TestPersonalDeliveryRefusals(t *testing.T) {
	e, person := personalEnv(t, newPersonalSlack(t), true)
	const path, test = "/api/me/delivery", "/api/me/delivery/test"
	for name, tc := range map[string]struct {
		method, path, body string
		auth               func(*http.Request)
		want               int
	}{
		"service key reads":  {http.MethodGet, path, "", withKey, http.StatusBadRequest},
		"service key tests":  {http.MethodPost, test, "", withKey, http.StatusBadRequest},
		"signed out":         {http.MethodGet, path, "", nil, http.StatusUnauthorized},
		"no csrf":            {http.MethodPost, test, "", person.apply(false), http.StatusForbidden},
		"wrong method read":  {http.MethodPut, path, "", person.apply(true), http.StatusMethodNotAllowed},
		"wrong method test":  {http.MethodGet, test, "", person.apply(false), http.StatusMethodNotAllowed},
		"not json":           {http.MethodPost, test, "nope", person.apply(true), http.StatusBadRequest},
		"unknown channel":    {http.MethodPost, test, `{"channels":["sms"]}`, person.apply(true), http.StatusBadRequest},
		"only the one asked": {http.MethodPost, test, `{"channels":["email"]}`, person.apply(true), http.StatusAccepted},
	} {
		if rr := call(e.s, tc.method, tc.path, tc.body, tc.auth); rr.Code != tc.want {
			t.Errorf("%s = %d %s, want %d", name, rr.Code, rr.Body.String(), tc.want)
		}
	}
}

func TestPersonalDeliveryTestIsRefusedWithoutADispatcher(t *testing.T) {
	slack := newPersonalSlack(t)
	e := newNotifyEnv(t, func(c *config.Config) {
		c.PersonalDelivery, c.DispatcherDisabled = true, true
		c.SlackBotToken, c.SlackAPIURL = dmToken, slack.srv.URL
	})
	person := addMember(t, e.s, personEmail)
	rr := call(e.s, http.MethodPost, "/api/me/delivery/test", "", person.apply(true))
	if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "DISPATCHER_ENABLED=false") {
		t.Fatalf("test = %d %s", rr.Code, rr.Body.String())
	}
	if jobs, err := e.s.deliveryStore.List(context.Background(), 0); err != nil || len(jobs) != 0 {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
}

// consoleCritical sends a GitHub security advisory, which a built-in locked rule makes critical.
func consoleCritical(e *notifyEnv, delivery string) *httptest.ResponseRecorder {
	return call(e.s, http.MethodPost, "/webhooks/github", `{"repository":{"full_name":"octo/repo"}}`, func(r *http.Request) {
		r.Header.Set("X-GitHub-Event", "security_advisory")
		r.Header.Set("X-GitHub-Delivery", delivery)
	})
}

// inTime runs send and fails the test if it does not return before the deadline.
func inTime(t *testing.T, what string, send func() *httptest.ResponseRecorder) string {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- send() }()
	select {
	case rr := <-done:
		if rr.Code != http.StatusAccepted {
			t.Fatalf("%s = %d %s", what, rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	case <-time.After(5 * time.Second):
		t.Fatalf("%s waited", what)
		return ""
	}
}

// blockedLookup is a personal delivery server whose Slack lookup answers only after release.
func blockedLookup(t *testing.T) (e *notifyEnv, lookups *atomic.Int32, entered <-chan struct{}, release func()) {
	t.Helper()
	calls, in, gate := &atomic.Int32{}, make(chan struct{}, 1), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users.lookupByEmail" {
			calls.Add(1)
			select {
			case in <- struct{}{}:
			default:
			}
			<-gate
		}
		_, _ = io.WriteString(w, `{"ok":false,"error":"users_not_found"}`)
	}))
	t.Cleanup(srv.Close)
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release) // runs before srv.Close, which waits for open requests
	e = newNotifyEnv(t, func(c *config.Config) {
		c.PersonalDelivery = true
		c.SlackWebhookURL = ""
		c.SlackBotToken, c.SlackAPIURL = dmToken, srv.URL
	})
	addMember(t, e.s, personEmail)
	e.setUpTaskify(t)
	return e, calls, in, release
}

func TestCriticalSendNeverWaitsForAPersonLookup(t *testing.T) {
	e, lookups, _, _ := blockedLookup(t)

	console := inTime(t, "console critical", func() *httptest.ResponseRecorder { return consoleCritical(e, "advisory-1") })
	if !strings.Contains(console, `"attentionClass":"critical"`) || !strings.Contains(console, `"status":"sent"`) {
		t.Fatalf("console critical = %s", console)
	}
	app := inTime(t, "app critical", func() *httptest.ResponseRecorder {
		return e.do(http.MethodPost, "/v1/notify", criticalBody("fire-lookup"))
	})
	if !strings.Contains(app, `"attentionClass":"critical"`) || !strings.Contains(app, `"decisionStatus":"sent"`) {
		t.Fatalf("app critical = %s", app)
	}
	mails := e.mail.sent()
	if len(mails) != 2 || mails[0].rcpts[0] != workspaceAdr || mails[1].rcpts[0] != notifyAddr {
		t.Fatalf("mail = %+v", mails)
	}
	if lookups.Load() != 0 || e.modelHits.Load() != 0 {
		t.Fatalf("lookups = %d, model calls = %d; want none", lookups.Load(), e.modelHits.Load())
	}
}

func TestCriticalIsDeliveredWhileTheDispatcherIsBlockedOnAPersonalJob(t *testing.T) {
	e, _, entered, release := blockedLookup(t)
	person, err := e.s.accounts.UserByEmail(context.Background(), personEmail)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-time.Minute)
	if _, err := e.s.deliveryStore.Enqueue(context.Background(), delivery.Job{
		ID: "blocked", EventID: "personal-test-blocked", Channel: delivery.ChannelSlack, Class: "standard", Title: "t",
		Status: delivery.StatusPending, NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
		TenantID: delivery.DefaultTenant, RecipientID: person.ID,
	}); err != nil {
		t.Fatal(err)
	}
	ran := make(chan error, 1)
	go func() {
		_, err := e.s.dispatcher.RunOnce(context.Background())
		ran <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the dispatcher did not start the lookup")
	}

	body := inTime(t, "critical", func() *httptest.ResponseRecorder { return consoleCritical(e, "advisory-2") })
	if !strings.Contains(body, `"status":"sent"`) || len(e.mail.sent()) != 1 {
		t.Fatalf("critical = %s, mail = %d", body, len(e.mail.sent()))
	}
	select {
	case err := <-ran:
		t.Fatalf("the dispatcher was not blocked: %v", err)
	default:
	}

	release()
	if err := <-ran; err != nil {
		t.Fatal(err)
	}
}

// With AUTH_EMAIL_VERIFICATION=required, a queued job of an unverified person is not sent. With
// off, it is sent.
func TestPersonalJobsNeedAVerifiedAddressOnlyWhenVerificationIsRequired(t *testing.T) {
	for _, mode := range []string{"required", "off"} {
		t.Run(mode, func(t *testing.T) {
			slack := newPersonalSlack(t)
			e := newNotifyEnv(t, func(c *config.Config) {
				c.PersonalDelivery = true
				c.AuthEmailVerification, c.ConsoleURL = mode, "https://console.example.test"
				c.SlackBotToken, c.SlackAPIURL = dmToken, slack.srv.URL
			})
			ctx := context.Background()
			for id, verified := range map[string]bool{"sure": true, "unsure": false} {
				if err := e.s.accounts.CreateUser(ctx, auth.User{ID: id, Email: id + "@corp.com", Role: auth.RoleMember, EmailVerified: verified}); err != nil {
					t.Fatal(err)
				}
				now := time.Now().Add(-time.Minute)
				for _, channel := range []string{delivery.ChannelEmail, delivery.ChannelSlack} {
					if _, err := e.s.deliveryStore.Enqueue(ctx, delivery.Job{
						ID: id + "-" + channel, EventID: "personal-test-" + id, Channel: channel, Class: "standard", Title: "t",
						Status: delivery.StatusPending, NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
						TenantID: delivery.DefaultTenant, RecipientID: id,
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if n, err := e.s.dispatcher.RunOnce(ctx); err != nil || n != 4 {
				t.Fatalf("RunOnce = %d, %v", n, err)
			}
			jobs, err := e.s.deliveryStore.List(ctx, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, j := range jobs {
				refused := mode == "required" && j.RecipientID == "unsure"
				if refused && (j.Status != delivery.StatusDead || j.LastError != "permanent delivery failure: person email is not verified") {
					t.Errorf("%s = %s %q, want refused", j.ID, j.Status, j.LastError)
				}
				// The fake Slack knows no address of these people, so only email can arrive.
				if !refused && j.Channel == delivery.ChannelEmail && j.Status != delivery.StatusSent {
					t.Errorf("%s = %s %q, want sent", j.ID, j.Status, j.LastError)
				}
			}
			want := 2
			if mode == "required" {
				want = 1
			}
			if got := len(e.mail.sent()); got != want {
				t.Errorf("mail = %d, want %d", got, want)
			}
		})
	}
}
