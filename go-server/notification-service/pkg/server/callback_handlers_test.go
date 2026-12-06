package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/callbacks"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/sms"
)

const (
	callbackPath   = "/v1/tenants/acme/callback"
	callbackHook   = "https://taskify.example.com/api/v1/webhooks/agentpulse"
	callbackSecret = "a-callback-secret-of-at-least-32-bytes!"
)

func allowTaskify(c *config.Config) { c.ActionsCallbackAllowedHosts = []string{"taskify.example.com"} }

func putBody(url string) string {
	b, _ := json.Marshal(map[string]string{"url": url})
	return string(b)
}

type callbackAnswer struct {
	URL       string    `json:"url"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func TestCallbackPutGetDelete(t *testing.T) {
	s := newAuthServer(t, allowTaskify)
	if rr := call(s, http.MethodGet, callbackPath, "", withBearer); rr.Code != http.StatusNotFound || strings.TrimSpace(rr.Body.String()) != `{"error":"callback not set"}` {
		t.Fatalf("get before put = %d %s", rr.Code, rr.Body.String())
	}
	rr := call(s, http.MethodPut, callbackPath, putBody(callbackHook), withBearer)
	if rr.Code != http.StatusOK {
		t.Fatalf("put = %d %s", rr.Code, rr.Body.String())
	}
	first := decode[callbackAnswer](t, rr)
	if first.URL != callbackHook || first.UpdatedAt.IsZero() {
		t.Fatalf("put answered %+v", first)
	}
	time.Sleep(5 * time.Millisecond)
	again := decode[callbackAnswer](t, call(s, http.MethodPut, callbackPath, putBody(callbackHook), withKey))
	if !again.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatalf("an identical repeat moved updatedAt: %v then %v", first.UpdatedAt, again.UpdatedAt)
	}
	if got := decode[callbackAnswer](t, call(s, http.MethodGet, callbackPath, "", withKey)); got != first {
		t.Fatalf("get = %+v, want %+v", got, first)
	}
	changed := decode[callbackAnswer](t, call(s, http.MethodPut, callbackPath, putBody(callbackHook+"2"), withBearer))
	if changed.URL != callbackHook+"2" || !changed.UpdatedAt.After(first.UpdatedAt) {
		t.Fatalf("a changed URL must replace it and move updatedAt: %+v", changed)
	}
	if rr := call(s, http.MethodDelete, callbackPath, "", withBearer); rr.Code != http.StatusNoContent || rr.Body.Len() != 0 {
		t.Fatalf("delete = %d %q", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodGet, callbackPath, "", withBearer); rr.Code != http.StatusNotFound {
		t.Fatalf("get after delete = %d", rr.Code)
	}
	if rr := call(s, http.MethodDelete, callbackPath, "", withBearer); rr.Code != http.StatusNoContent {
		t.Fatalf("deleting again = %d, want 204", rr.Code)
	}
}

func TestCallbackPutRefusalsAreBadRequestAndSaveNothing(t *testing.T) {
	s := newAuthServer(t, allowTaskify)
	cases := map[string]struct{ body, want string }{
		"not https":       {putBody("http://taskify.example.com/h"), "https"},
		"host not listed": {putBody("https://evil.example.com/h"), "not allowed"},
		"user info":       {putBody("https://u:p@taskify.example.com/h"), "user info"},
		"fragment":        {putBody(callbackHook + "#x"), "fragment"},
		"too long":        {putBody("https://taskify.example.com/" + strings.Repeat("a", callbacks.MaxURLLen)), "at most"},
		"missing url":     {`{}`, "required"},
		"empty url":       {`{"url":""}`, "required"},
		"relative":        {putBody("/hook"), "absolute"},
		"unknown key":     {`{"url":"` + callbackHook + `","secret":"x"}`, `unknown field \"secret\"`},
		"bad json":        {`{"url":`, "invalid"},
		"wrong type":      {`{"url":5}`, "invalid"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			rr := call(s, http.MethodPut, callbackPath, c.body, withBearer)
			if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), c.want) {
				t.Fatalf("= %d %s, want 400 containing %q", rr.Code, rr.Body.String(), c.want)
			}
			if strings.Contains(rr.Body.String(), "taskify.example.com/") || strings.Contains(rr.Body.String(), "evil.example.com") {
				t.Fatalf("the refusal repeats the url: %s", rr.Body.String())
			}
			if got := call(s, http.MethodGet, callbackPath, "", withBearer); got.Code != http.StatusNotFound {
				t.Fatalf("a refused PUT saved something: get = %d", got.Code)
			}
		})
	}
}

func TestCallbackEmptyAllowListRefusesEveryURL(t *testing.T) {
	s := newAuthServer(t, nil)
	rr := call(s, http.MethodPut, callbackPath, putBody(callbackHook), withBearer)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "ACTIONS_CALLBACK_ALLOWED_HOSTS") {
		t.Fatalf("= %d %s", rr.Code, rr.Body.String())
	}
}

func TestCallbackRefusesTheDefaultTenantInAnyCaseOnEveryVerb(t *testing.T) {
	s := newAuthServer(t, allowTaskify)
	for _, id := range []string{"default", "Default", "DEFAULT", "dEfAuLt", "bad%20id", "%20acme"} {
		path := "/v1/tenants/" + id + "/callback"
		for _, method := range []string{http.MethodPut, http.MethodGet, http.MethodDelete} {
			rr := call(s, method, path, putBody(callbackHook), withBearer)
			if rr.Code != http.StatusBadRequest {
				t.Errorf("%s %s = %d, want 400", method, path, rr.Code)
			}
		}
	}
}

func TestCallbackAuthentication(t *testing.T) {
	s := newAuthServer(t, allowTaskify)
	admin := signIn(t, s, adminEmail, adminPass)
	for name, edit := range map[string]func(*http.Request){
		"no key": nil, "wrong bearer": func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") }, "session": admin.apply(true),
	} {
		for _, method := range []string{http.MethodPut, http.MethodGet, http.MethodDelete} {
			if rr := call(s, method, callbackPath, putBody(callbackHook), edit); rr.Code != http.StatusUnauthorized {
				t.Errorf("%s %s = %d, want 401", name, method, rr.Code)
			}
		}
	}
	if rr := call(s, http.MethodGet, callbackPath, "", withKey); rr.Code != http.StatusNotFound {
		t.Fatalf("an unauthenticated PUT must save nothing, get = %d", rr.Code)
	}
}

func TestCallbackMethodsRoutesAndSize(t *testing.T) {
	s := newAuthServer(t, func(c *config.Config) { allowTaskify(c); c.MaxBodyBytes = 128 })
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		if rr := call(s, method, callbackPath, `{}`, withBearer); rr.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 405", method, rr.Code)
		}
	}
	for _, path := range []string{callbackPath + "/", callbackPath + "/x", "/v1/tenants/acme/callbacks", "/v1/tenants/acme"} {
		if rr := call(s, http.MethodGet, path, "", withBearer); rr.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rr.Code)
		}
	}
	if rr := call(s, http.MethodPut, callbackPath, putBody("https://taskify.example.com/"+strings.Repeat("a", 200)), withBearer); rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized PUT = %d, want 413", rr.Code)
	}
	if got := routeLabel(callbackPath); got != "/v1/tenants" {
		t.Errorf("routeLabel = %q, want /v1/tenants", got)
	}
}

func TestCallbackOfAnotherTenantIsNotVisible(t *testing.T) {
	s := newAuthServer(t, allowTaskify)
	call(s, http.MethodPut, "/v1/tenants/t1/callback", putBody(callbackHook), withBearer)
	if rr := call(s, http.MethodGet, "/v1/tenants/t2/callback", "", withBearer); rr.Code != http.StatusNotFound {
		t.Fatalf("t2 reads t1's callback: %d %s", rr.Code, rr.Body.String())
	}
	call(s, http.MethodPut, "/v1/tenants/t2/callback", putBody(callbackHook+"?b=1"), withBearer)
	call(s, http.MethodDelete, "/v1/tenants/t2/callback", "", withBearer)
	if rr := call(s, http.MethodGet, "/v1/tenants/t1/callback", "", withBearer); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), callbackHook) {
		t.Fatalf("deleting t2's must keep t1's: %d %s", rr.Code, rr.Body.String())
	}
}

func TestCallbackSetAndDeleteAreAuditedWithTheHostOnly(t *testing.T) {
	s := newAuthServer(t, allowTaskify)
	call(s, http.MethodPut, callbackPath, putBody(callbackHook+"?token=SECRETQUERY"), withBearer)
	call(s, http.MethodDelete, callbackPath, "", withBearer)
	audit := call(s, http.MethodGet, "/api/audit", "", withKey).Body.String()
	for _, want := range []string{"tenant_callback.set", "tenant_callback.delete", "taskify.example.com"} {
		if !strings.Contains(audit, want) {
			t.Errorf("audit lacks %q: %s", want, audit)
		}
	}
	for _, private := range []string{"SECRETQUERY", "api/v1/webhooks", "token="} {
		if strings.Contains(audit, private) {
			t.Errorf("audit leaks %q: %s", private, audit)
		}
	}
}

type failingCallbackStore struct{}

func (failingCallbackStore) Put(context.Context, string, string) error {
	return errors.New("store down")
}
func (failingCallbackStore) Get(context.Context, string) (callbacks.Callback, error) {
	return callbacks.Callback{}, errors.New("store down")
}
func (failingCallbackStore) Delete(context.Context, string) error { return errors.New("store down") }

func TestCallbackStoreFailureIs500AndLogsNoURL(t *testing.T) {
	var logs strings.Builder
	s := newAuthServer(t, allowTaskify)
	s.logger = captureLogger(&logs)
	s.callbacks = callbacks.NewService(failingCallbackStore{}, callbacks.Policy{AllowedHosts: []string{"taskify.example.com"}})
	for _, method := range []string{http.MethodPut, http.MethodGet, http.MethodDelete} {
		rr := call(s, method, "/v1/tenants/acme-co/callback", putBody(callbackHook+"?token=SECRETQUERY"), withBearer)
		if rr.Code != http.StatusInternalServerError || strings.Contains(rr.Body.String(), "store down") {
			t.Errorf("%s = %d %s, want 500 without the cause", method, rr.Code, rr.Body.String())
		}
	}
	out := logs.String()
	if !strings.Contains(out, "callback request failed") {
		t.Fatalf("the store failure must be logged:\n%s", out)
	}
	for _, private := range []string{"SECRETQUERY", "api/v1/webhooks", "acme-co"} {
		if strings.Contains(out, private) {
			t.Fatalf("%q reached the logs:\n%s", private, out)
		}
	}
}

// fakeApp records callbacks and answers from a script (the last status repeats).
type fakeApp struct {
	mu     sync.Mutex
	status []int
	n      int
	bodies []string
	times  []string
	sigs   []string
	srv    *httptest.Server
}

func newFakeApp(t *testing.T, status ...int) *fakeApp {
	t.Helper()
	a := &fakeApp{status: status}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.bodies = append(a.bodies, string(b))
		a.times = append(a.times, r.Header.Get(callbacks.TimestampHeader))
		a.sigs = append(a.sigs, r.Header.Get(callbacks.SignatureHeader))
		code := a.status[min(a.n, len(a.status)-1)]
		a.n++
		w.WriteHeader(code)
	}))
	t.Cleanup(a.srv.Close)
	return a
}

// newCallbackServer starts a server that signs callbacks and may post to the loopback fake app.
func newCallbackServer(t *testing.T, logs *strings.Builder) *Server {
	t.Helper()
	s := newDeliveryServer(t, func(c *config.Config) {
		c.ActionsCallbackAllowedHosts = []string{"127.0.0.1"}
		c.ActionsCallbackAllowInsecure = true
		c.ActionsCallbackSecret = callbackSecret
	})
	if logs != nil {
		s.logger = captureLogger(logs)
	}
	return s
}

func enqueueCallback(t *testing.T, s *Server, id string) {
	t.Helper()
	now := time.Now()
	ok, err := s.deliveryStore.Enqueue(context.Background(), delivery.Job{
		ID: delivery.NewJobID(), EventID: id, Channel: delivery.ChannelCallback, Title: "snooze",
		Message: `{"callbackId":"` + id + `","tenantId":"acme"}`, Status: delivery.StatusPending,
		NextAttemptAt: now.Add(-time.Minute), CreatedAt: now, UpdatedAt: now, TenantID: "acme", RecipientID: "u1",
	})
	if err != nil || !ok {
		t.Fatalf("enqueue: %v %v", ok, err)
	}
}

func TestServerSendsASignedCallbackFromTheQueue(t *testing.T) {
	app := newFakeApp(t, 200)
	s := newCallbackServer(t, nil)
	if _, err := s.callbacks.Set(context.Background(), "acme", app.srv.URL+"/hook"); err != nil {
		t.Fatalf("set: %v", err)
	}
	enqueueCallback(t, s, "cb-wired")
	if n, err := s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(app.bodies) != 1 || app.bodies[0] != `{"callbackId":"cb-wired","tenantId":"acme"}` {
		t.Fatalf("app received %v", app.bodies)
	}
	signer, _ := callbacks.NewSigner(callbackSecret)
	ts, _ := strconv.ParseInt(app.times[0], 10, 64)
	if !signer.Verify(ts, []byte(app.bodies[0]), app.sigs[0]) {
		t.Fatal("the callback is not signed with ACTIONS_CALLBACK_SECRET")
	}
}

func TestServerDeadCallbackIsLoggedWithoutSecretsAndCounted(t *testing.T) {
	app := newFakeApp(t, 400)
	var logs strings.Builder
	s := newCallbackServer(t, &logs)
	if _, err := s.callbacks.Set(context.Background(), "acme", app.srv.URL+"/secret/path?token=SECRETQUERY"); err != nil {
		t.Fatal(err)
	}
	enqueueCallback(t, s, "cb-dead")
	if n, _ := s.dispatcher.RunOnce(context.Background()); n != 1 {
		t.Fatalf("handled %d", n)
	}
	if s.metrics.CallbacksDead() != 1 {
		t.Fatalf("callbacks_dead_total = %d, want 1", s.metrics.CallbacksDead())
	}
	out := logs.String()
	for _, want := range []string{"callback dead-lettered", "tenant_id=acme", "callback_id=cb-dead", "attempts=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	for _, private := range []string{"/secret/path", "SECRETQUERY", app.sigs[0], callbackSecret, `"tenantId"`} {
		if strings.Contains(out, private) {
			t.Fatalf("%q reached the logs:\n%s", private, out)
		}
	}
	metrics := call(s, http.MethodGet, "/metrics", "", withKey).Body.String()
	if !strings.Contains(metrics, "callbacks_dead_total 1") {
		t.Fatalf("/metrics lacks the counter:\n%s", metrics)
	}
}

func TestServerWithoutASecretSendsNoCallbacks(t *testing.T) {
	app := newFakeApp(t, 200)
	s := newDeliveryServer(t, func(c *config.Config) {
		c.ActionsCallbackAllowedHosts, c.ActionsCallbackAllowInsecure = []string{"127.0.0.1"}, true
	})
	_, _ = s.callbacks.Set(context.Background(), "acme", app.srv.URL+"/hook")
	enqueueCallback(t, s, "cb-nosecret")
	_, _ = s.dispatcher.RunOnce(context.Background())
	if len(app.bodies) != 0 {
		t.Fatal("without ACTIONS_CALLBACK_SECRET nothing may be posted")
	}
}

func TestCallbackDeadLetterHookIgnoresOtherChannels(t *testing.T) {
	s := newCallbackServer(t, nil)
	s.callbackDeadLettered(delivery.Job{Channel: delivery.ChannelEmail}, errors.New("x"))
	if s.metrics.CallbacksDead() != 0 {
		t.Fatal("only callbacks are counted")
	}
}

// TestCriticalEventIsDeliveredInlineWhileEveryCallbackFails proves the sacred invariant is
// untouched: a critical event is texted at once and logged as direct, never queued, while the
// queue holds callbacks that fail every attempt and die.
func TestCriticalEventIsDeliveredInlineWhileEveryCallbackFails(t *testing.T) {
	app := newFakeApp(t, 503)
	s := newCallbackServer(t, nil)
	if _, err := s.callbacks.Set(context.Background(), "acme", app.srv.URL+"/hook"); err != nil {
		t.Fatal(err)
	}
	enqueueCallback(t, s, "cb-failing")
	// Drive the callback to death: the queue lease and backoff are bypassed by requeueing the clock.
	for i := 0; i < callbacks.MaxAttempts; i++ {
		_, _ = s.dispatcher.WithClock(func() time.Time { return time.Now().Add(time.Duration(i+1) * 2 * time.Hour) }).RunOnce(context.Background())
	}
	if s.metrics.CallbacksDead() != 1 {
		t.Fatalf("the callback must be dead after %d attempts, counter = %d", callbacks.MaxAttempts, s.metrics.CallbacksDead())
	}
	s.dispatcher.WithClock(time.Now)

	mock := s.smsGateway.(*sms.Mock)
	rr := webhook(s, "security_advisory", "crit-1", `{"action":"published","repository":{"full_name":"acme/web"}}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("webhook = %d %s", rr.Code, rr.Body.String())
	}
	if len(mock.Sent()) != 1 || !strings.Contains(mock.Sent()[0].Text, "CRITICAL") {
		t.Fatalf("critical must be texted inline: %+v", mock.Sent())
	}
	list := decode[deliveriesBody](t, inboxCall(s, http.MethodGet, "/api/deliveries", ""))
	if len(list.Deliveries) != 1 || !list.Deliveries[0].Direct || list.Deliveries[0].Status != delivery.StatusSent {
		t.Fatalf("the critical event must be logged as a direct delivery: %+v", list)
	}
	if n, _ := s.dispatcher.RunOnce(context.Background()); n != 0 {
		t.Fatal("a critical event must never be queued")
	}
}

func TestServerRefusesAShortCallbackSecretAtStart(t *testing.T) {
	t.Setenv("ACTIONS_CALLBACK_SECRET", "short")
	if _, err := config.LoadConfig(); err == nil {
		t.Fatal("a short secret must stop the service from starting")
	}
}
