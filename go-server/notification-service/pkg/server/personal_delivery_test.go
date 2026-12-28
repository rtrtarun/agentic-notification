package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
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
