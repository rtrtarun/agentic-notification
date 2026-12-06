package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/callbacks"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/telemetry"
)

const (
	actionSecret = "an-action-signing-secret-of-32-bytes-or-more"
	actionTenant = "acme"
)

// actionEnv is a server with action links on, a fake app behind the tenant's callback URL and one
// stored notification for u1 (title with markup, taskId and jobId in the payload).
type actionEnv struct {
	s    *Server
	app  *fakeApp
	logs *strings.Builder
	at   time.Time
}

func actionConfig(c *config.Config) {
	c.ActionsCallbackAllowedHosts = []string{"127.0.0.1"}
	c.ActionsCallbackAllowInsecure = true
	c.ActionsCallbackSecret = callbackSecret
	c.ActionsSigningSecret = actionSecret
	c.ActionsPublicBaseURL = "https://actions.example.test"
}

func newActionEnv(t *testing.T) *actionEnv {
	t.Helper()
	logs := &strings.Builder{}
	s := newDeliveryServer(t, actionConfig)
	s.logger = captureLogger(logs)
	app := newFakeApp(t, 200)
	if _, err := s.callbacks.Set(context.Background(), actionTenant, app.srv.URL+"/hook"); err != nil {
		t.Fatal(err)
	}
	e := &actionEnv{s: s, app: app, logs: logs, at: time.Now().UTC().Add(-time.Hour)}
	e.save(t, "n-1", event.AttentionStandard)
	return e
}

func (e *actionEnv) save(t *testing.T, id, class string) {
	t.Helper()
	err := e.s.eventRepo.Save(context.Background(), event.Event{
		ID: id, Source: "taskify", EventType: "task.assigned", AttentionClass: class, TenantID: actionTenant, RecipientID: "u1",
		CreatedAt: e.at, Title: `Write <b>the</b> "report"`,
		DecisionState: &event.DecisionState{Status: event.DecisionSent, Reason: "rule"},
		Payload:       map[string]any{"taskId": "T-42", "jobId": "J-7", "actionUrls": map[string]any{"view": "https://taskify.example/t/42"}},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (e *actionEnv) token(t *testing.T, id, action string) string {
	t.Helper()
	got, ok, err := e.s.eventRepo.(actions.Events).GetForRecipient(context.Background(), actionTenant, "u1", id)
	if err != nil || !ok {
		t.Fatalf("read %s: %v %v", id, ok, err)
	}
	tok, err := e.s.actions.Codec().Mint(actionTenant, "u1", id, action, got.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (e *actionEnv) get(token string) *httptest.ResponseRecorder {
	return call(e.s, http.MethodGet, "/v1/actions/"+token, "", nil)
}

func (e *actionEnv) post(token, csrf string) *httptest.ResponseRecorder {
	return call(e.s, http.MethodPost, "/v1/actions/"+token, url.Values{actions.FormField: {csrf}}.Encode(), formType)
}

func formType(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }

func (e *actionEnv) jobs(t *testing.T) []delivery.Job {
	t.Helper()
	jobs, err := e.s.deliveryStore.ClaimTenant(context.Background(), time.Now().Add(time.Hour), time.Minute, 100)
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func (e *actionEnv) signals(t *testing.T) []feedback.EventFeedback {
	t.Helper()
	return tenantFeedbackRows(t, e.s, actionTenant)
}

func requireStatus(t *testing.T, name string, rr *httptest.ResponseRecorder, want int, text string) {
	t.Helper()
	if rr.Code != want {
		t.Fatalf("%s = %d, want %d: %s", name, rr.Code, want, rr.Body.String())
	}
	if text != "" && !strings.Contains(rr.Body.String(), text) {
		t.Fatalf("%s page lacks %q: %s", name, text, rr.Body.String())
	}
}

func TestActionsGetConfirmsAndWritesNothing(t *testing.T) {
	e := newActionEnv(t)
	tok := e.token(t, "n-1", "complete")
	rr := e.get(tok) // no API key
	requireStatus(t, "GET", rr, http.StatusOK, "Mark done")
	body := rr.Body.String()
	if strings.Contains(body, "<b>the</b>") || !strings.Contains(body, "&lt;b&gt;the&lt;/b&gt;") {
		t.Errorf("the title was not escaped: %s", body)
	}
	if !strings.Contains(body, `<form method="POST">`) || strings.Contains(body, "action=") ||
		!strings.Contains(body, `name="csrf" value="`+e.s.actions.CSRF(tok)+`"`) {
		t.Errorf("confirmation form: %s", body)
	}
	if len(e.jobs(t)) != 0 || len(e.signals(t)) != 0 {
		t.Fatal("a GET changed something")
	}
}

func TestActionsPostActsOnceAndTheAppReceivesOneSignedCallback(t *testing.T) {
	e := newActionEnv(t)
	tok := e.token(t, "n-1", "snooze_2h")
	csrf := e.s.actions.CSRF(tok)

	rr := e.post(tok, csrf)
	requireStatus(t, "POST", rr, http.StatusOK, "Done")
	if !strings.Contains(rr.Body.String(), `href="https://taskify.example/t/42" rel="noreferrer noopener"`) {
		t.Errorf("the done page lacks the view link: %s", rr.Body.String())
	}
	rows := e.signals(t)
	if len(rows) != 1 || rows[0].Action != feedback.SignalSnoozed || rows[0].SnoozeDuration != "2h" || rows[0].EventID != "n-1" {
		t.Fatalf("signals = %+v", rows)
	}
	jobs := e.jobs(t)
	if len(jobs) != 1 || jobs[0].Channel != delivery.ChannelCallback || jobs[0].EventID != actions.CallbackID(tok) ||
		jobs[0].TenantID != actionTenant || !strings.Contains(jobs[0].Message, `"action":"snooze","duration":"2h","taskId":"T-42"`) {
		t.Fatalf("jobs = %+v", jobs)
	}
}

func TestActionsEndToEndThroughTheDispatcher(t *testing.T) {
	e := newActionEnv(t)
	tok := e.token(t, "n-1", "approve")
	requireStatus(t, "POST", e.post(tok, e.s.actions.CSRF(tok)), http.StatusOK, "Done")

	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(e.app.bodies) != 1 {
		t.Fatalf("the app received %d callbacks", len(e.app.bodies))
	}
	want := fmt.Sprintf(`{"callbackId":%q,"tenantId":"acme","userId":"u1","notificationId":"n-1","action":"approve","jobId":"J-7","occurredAt":`, actions.CallbackID(tok))
	if !strings.HasPrefix(e.app.bodies[0], want) {
		t.Fatalf("body = %s", e.app.bodies[0])
	}
	signer, _ := callbacks.NewSigner(callbackSecret)
	ts, _ := strconv.ParseInt(e.app.times[0], 10, 64)
	if !signer.Verify(ts, []byte(e.app.bodies[0]), e.app.sigs[0]) {
		t.Fatal("the callback is not signed with ACTIONS_CALLBACK_SECRET")
	}

	// A second POST says so and queues nothing.
	requireStatus(t, "replay", e.post(tok, e.s.actions.CSRF(tok)), http.StatusOK, "This was already done")
	if n, _ := e.s.dispatcher.RunOnce(context.Background()); n != 0 || len(e.app.bodies) != 1 {
		t.Fatalf("a replay queued a callback: handled %d, app got %d", n, len(e.app.bodies))
	}
	if len(e.signals(t)) != 1 {
		t.Fatal("a replay recorded a second signal")
	}
	requireStatus(t, "GET after use", e.get(tok), http.StatusOK, "This was already done")
	if strings.Contains(e.get(tok).Body.String(), "<form") {
		t.Fatal("a used link must show no form")
	}
}

func TestActionsEveryStatus(t *testing.T) {
	e := newActionEnv(t)
	tok := e.token(t, "n-1", "complete")
	csrf := e.s.actions.CSRF(tok)

	requireStatus(t, "forged GET", e.get("v1.eyJ0IjoiYSJ9.AAAA"), http.StatusNotFound, "This link isn&#39;t valid")
	requireStatus(t, "garbage GET", e.get("garbage"), http.StatusNotFound, "")
	requireStatus(t, "empty GET", call(e.s, http.MethodGet, "/v1/actions/", "", nil), http.StatusNotFound, "")
	requireStatus(t, "extra segment", call(e.s, http.MethodGet, "/v1/actions/"+tok+"/more", "", nil), http.StatusNotFound, "")
	requireStatus(t, "forged POST", e.post("v1.eyJ0IjoiYSJ9.AAAA", "x"), http.StatusNotFound, "")
	requireStatus(t, "unknown notification", e.get(e.mintFor(t, "n-gone")), http.StatusNotFound, "")

	requireStatus(t, "missing csrf", e.post(tok, ""), http.StatusForbidden, "")
	requireStatus(t, "wrong csrf", e.post(tok, strings.Repeat("0", 32)), http.StatusForbidden, "")
	noForm := call(e.s, http.MethodPost, "/v1/actions/"+tok, "", nil)
	requireStatus(t, "no form body", noForm, http.StatusForbidden, "")
	requireStatus(t, "bad form", call(e.s, http.MethodPost, "/v1/actions/"+tok, "csrf=%zz", formType), http.StatusBadRequest, "")
	big := call(e.s, http.MethodPost, "/v1/actions/"+tok, "csrf="+csrf+"&pad="+strings.Repeat("a", actions.MaxFormBytes), formType)
	requireStatus(t, "large form", big, http.StatusRequestEntityTooLarge, "")
	if len(e.jobs(t)) != 0 || len(e.signals(t)) != 0 {
		t.Fatal("a refused request wrote something")
	}

	for _, m := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead} {
		rr := call(e.s, m, "/v1/actions/"+tok, "", nil)
		if rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != "GET, POST" {
			t.Errorf("%s = %d Allow %q, want 405 with Allow: GET, POST", m, rr.Code, rr.Header().Get("Allow"))
		}
	}

	e.s.actions.WithClock(func() time.Time { return e.at.Add(actions.TokenTTL + time.Hour) })
	requireStatus(t, "expired GET", e.get(tok), http.StatusGone, "This link has expired")
	requireStatus(t, "expired POST", e.post(tok, csrf), http.StatusGone, "")
}

func (e *actionEnv) mintFor(t *testing.T, id string) string {
	t.Helper()
	tok, err := e.s.actions.Codec().Mint(actionTenant, "u1", id, "complete", e.at)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestActionsAnswerWithTheSecurityHeadersAtEveryStatus(t *testing.T) {
	e := newActionEnv(t)
	tok := e.token(t, "n-1", "complete")
	for name, rr := range map[string]*httptest.ResponseRecorder{
		"200 confirm": e.get(tok), "404": e.get("nope"), "403": e.post(tok, ""), "405": call(e.s, http.MethodPut, "/v1/actions/"+tok, "", nil),
		"200 done": e.post(tok, e.s.actions.CSRF(tok)),
	} {
		h := rr.Header()
		for k, want := range map[string]string{
			"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY",
			"Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'",
		} {
			if h.Get(k) != want {
				t.Errorf("%s: %s = %q, want %q", name, k, h.Get(k), want)
			}
		}
		if !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
			t.Errorf("%s: Content-Type = %q", name, h.Get("Content-Type"))
		}
		if h.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: the action route must not send CORS headers", name)
		}
	}
}

func TestActionsAreNotReadyWithoutACallbackAndTheLinkSurvives(t *testing.T) {
	e := newActionEnv(t)
	tok := e.token(t, "n-1", "complete")
	if err := e.s.callbacks.Delete(context.Background(), actionTenant); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, "no callback url", e.post(tok, e.s.actions.CSRF(tok)), http.StatusServiceUnavailable, "Nothing was changed")
	requireStatus(t, "GET still confirms", e.get(tok), http.StatusOK, "Mark done")
	if _, err := e.s.callbacks.Set(context.Background(), actionTenant, e.app.srv.URL+"/hook"); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, "after setup", e.post(tok, e.s.actions.CSRF(tok)), http.StatusOK, "Done")
}

func TestActionsWithoutACallbackSecretAnswer503(t *testing.T) {
	s := newDeliveryServer(t, func(c *config.Config) {
		actionConfig(c)
		c.ActionsCallbackSecret = ""
	})
	e := &actionEnv{s: s, at: time.Now().UTC().Add(-time.Hour)}
	e.save(t, "n-1", event.AttentionStandard)
	tok := e.token(t, "n-1", "complete")
	requireStatus(t, "no callback secret", e.post(tok, s.actions.CSRF(tok)), http.StatusServiceUnavailable, "")
}

func TestActionsWithoutASigningSecretAnswerNotValid(t *testing.T) {
	s := newDeliveryServer(t, nil)
	if s.actions != nil {
		t.Fatal("the service must be off without ACTIONS_SIGNING_SECRET")
	}
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		rr := call(s, m, "/v1/actions/v1.abc.def", "", formType)
		requireStatus(t, m, rr, http.StatusNotFound, "This link isn&#39;t valid")
	}
}

func TestActionsRouteNeedsNoKeyButEveryOtherV1RouteStillDoes(t *testing.T) {
	e := newActionEnv(t)
	for _, path := range []string{"/v1/notify", "/v1/feedback", "/v1/rules", "/v1/tenants/acme/callback"} {
		if rr := call(e.s, http.MethodPost, path, "{}", nil); rr.Code != http.StatusUnauthorized {
			t.Errorf("%s without a key = %d, want 401", path, rr.Code)
		}
	}
	if rr := e.get(e.token(t, "n-1", "complete")); rr.Code != http.StatusOK {
		t.Errorf("the action route without a key = %d, want 200", rr.Code)
	}
	// A signed-in session does not grant anything either: the page is the same with or without a key.
	if rr := call(e.s, http.MethodGet, "/v1/actions/nope", "", withKey); rr.Code != http.StatusNotFound {
		t.Errorf("with a key = %d, want 404", rr.Code)
	}
}

type brokenActionStore struct{}

func (brokenActionStore) Redeem(context.Context, actions.Use, delivery.Job, feedback.EventFeedback) (bool, error) {
	return false, errors.New("store down")
}
func (brokenActionStore) Used(context.Context, string, string) (bool, error) {
	return false, errors.New("store down")
}

func TestActionsStoreFailureIs500AndLogsNoSecret(t *testing.T) {
	e := newActionEnv(t)
	tok := e.token(t, "n-1", "complete")
	csrf := e.s.actions.CSRF(tok)
	events, _ := e.s.eventRepo.(actions.Events)
	e.s.actions = actions.NewService(e.s.actions.Codec(), brokenActionStore{}, events, e.s.callbacks, true)

	requireStatus(t, "Used fails", e.get(tok), http.StatusInternalServerError, "Nothing was changed")
	requireStatus(t, "Redeem fails", e.post(tok, csrf), http.StatusInternalServerError, "Nothing was changed")
	if !strings.Contains(e.logs.String(), "action request failed") {
		t.Error("a store failure must be logged")
	}
	for _, secret := range []string{tok, actions.Hash(tok), csrf, strings.Split(tok, ".")[1]} {
		if strings.Contains(e.logs.String(), secret) {
			t.Errorf("a secret reached the log: %.12q", secret)
		}
	}
}

type spanRecorder struct {
	mu    sync.Mutex
	spans []telemetry.SpanData
}

func (r *spanRecorder) Export(s telemetry.SpanData) {
	r.mu.Lock()
	r.spans = append(r.spans, s)
	r.mu.Unlock()
}

func TestActionsNeverLeakTheTokenInLogsMetricsOrSpans(t *testing.T) {
	e := newActionEnv(t)
	rec := &spanRecorder{}
	e.s.tracer.WithExporter(rec)

	tok := e.token(t, "n-1", "complete")
	csrf := e.s.actions.CSRF(tok)
	forged := tok[:len(tok)-2] + "xx"
	expiredEnv := e.mintFor(t, "n-1")
	e.get(tok)
	e.get(forged)
	e.post(forged, csrf)
	e.post(tok, "")
	e.post(tok, csrf) // acts
	e.post(tok, csrf) // replay
	e.s.actions.WithClock(func() time.Time { return e.at.Add(actions.TokenTTL + time.Hour) })
	e.get(expiredEnv)
	e.post(expiredEnv, csrf)

	claimsPart := strings.Split(tok, ".")[1]
	metrics := call(e.s, http.MethodGet, "/metrics", "", withKey).Body.String()
	var spans strings.Builder
	rec.mu.Lock()
	for _, s := range rec.spans {
		fmt.Fprintf(&spans, "%+v\n", s)
	}
	if len(rec.spans) == 0 {
		t.Error("no span was exported: the test proves nothing")
	}
	rec.mu.Unlock()

	for place, text := range map[string]string{"log": e.logs.String(), "metrics": metrics, "spans": spans.String()} {
		for what, secret := range map[string]string{"token": tok, "forged token": forged, "expired token": expiredEnv, "claims": claimsPart,
			"hash": actions.Hash(tok), "csrf": csrf, "callback id": actions.CallbackID(tok)} {
			if strings.Contains(text, secret) {
				t.Errorf("the %s reached the %s", what, place)
			}
		}
		if strings.Contains(text, "/v1/actions/v1") || strings.Contains(text, "/v1/actions/nope") {
			t.Errorf("a real action path reached the %s", place)
		}
	}
	if !strings.Contains(e.logs.String(), `path=/v1/actions/{token}`) {
		t.Errorf("the access log must name the route template: %s", e.logs.String())
	}
	if !strings.Contains(metrics, `/v1/actions/{token}`) {
		t.Error("the metrics must carry the template label")
	}
	if !strings.Contains(spans.String(), "GET /v1/actions/{token}") || !strings.Contains(spans.String(), "POST /v1/actions/{token}") {
		t.Errorf("spans must be named after the template: %s", spans.String())
	}
}

func TestRouteLabelAndLogPathForActions(t *testing.T) {
	for _, p := range []string{"/v1/actions/abc", "/v1/actions/v1.x.y", "/v1/actions/", "/v1/actions/a/b"} {
		if routeLabel(p) != "/v1/actions/{token}" || logPath(p) != "/v1/actions/{token}" {
			t.Errorf("%s: label %q, log %q", p, routeLabel(p), logPath(p))
		}
	}
	if routeLabel("/v1/actions") != "other" || routeLabel("/v1/notify") != "/v1/notify" {
		t.Error("only the token path has the template label")
	}
}

func TestInitActionsFailsWhenTheEventStoreCannotLookUpRecipients(t *testing.T) {
	s := newDeliveryServer(t, actionConfig)
	s.eventRepo = nil
	if err := s.initActions(); err == nil {
		t.Fatal("initActions must fail without a recipient lookup")
	}
}

func TestInitActionsWarnsWhenRetentionIsShorterThanTheLinkLife(t *testing.T) {
	logs := &strings.Builder{}
	s := newDeliveryServer(t, func(c *config.Config) { actionConfig(c); c.EventRetention = 24 * time.Hour })
	s.logger = captureLogger(logs)
	if err := s.initActions(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "EVENT_RETENTION is shorter") {
		t.Errorf("no retention warning: %s", logs.String())
	}
	logs.Reset()
	s2 := newDeliveryServer(t, nil)
	s2.logger = captureLogger(logs)
	_ = s2.initActions()
	if !strings.Contains(logs.String(), "ACTIONS_PUBLIC_BASE_URL is unset") {
		t.Errorf("no 'no links' note: %s", logs.String())
	}
}
