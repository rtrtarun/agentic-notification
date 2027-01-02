package server

import (
	"bytes"
	"context"
	"errors"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/appnotify"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/ratelimit"
)

// limitedServer is a server whose callers may make perMinute requests to each group, on a
// clock the test moves.
func limitedServer(t *testing.T, perMinute int, mutate func(*config.Config)) (*Server, func(time.Duration)) {
	t.Helper()
	s := newAuthServer(t, mutate)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	s.limiter = ratelimit.NewMemoryLimiter(perMinute, func() time.Time { return now })
	return s, func(d time.Duration) { now = now.Add(d) }
}

func toolStep(id string) string { return `{"id":"` + id + `","eventType":"tool.call.failed"}` }

func wantLimited(t *testing.T, rr *httptest.ResponseRecorder, retryAfter string) {
	t.Helper()
	if rr.Code != http.StatusTooManyRequests || rr.Header().Get("Retry-After") != retryAfter ||
		strings.TrimSpace(rr.Body.String()) != `{"error":"rate limit exceeded"}` {
		t.Fatalf("= %d retry-after %q %s, want 429 after %s", rr.Code, rr.Header().Get("Retry-After"), rr.Body.String(), retryAfter)
	}
}

func wantAllowed(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	if rr.Code == http.StatusTooManyRequests || rr.Code == http.StatusUnauthorized {
		t.Fatalf("= %d %s, want the request to pass the limit", rr.Code, rr.Body.String())
	}
}

func TestServerBuildsTheLimiterFromTheSetting(t *testing.T) {
	if s := newAuthServer(t, nil); s.cfg.RateLimitPerMinute != 600 || s.limiter == nil {
		t.Fatalf("default = %d, limiter %v; want 600 and on", s.cfg.RateLimitPerMinute, s.limiter)
	}
	off := newAuthServer(t, func(c *config.Config) { c.RateLimitPerMinute = 0 })
	if off.limiter != nil {
		t.Fatal("0 turns the limit off")
	}
	for i := 0; i < 5; i++ {
		wantAllowed(t, call(off, http.MethodPost, "/api/events", `{}`, withKey))
	}
	one := newAuthServer(t, func(c *config.Config) { c.RateLimitPerMinute = 1 })
	wantAllowed(t, call(one, http.MethodGet, "/api/traces", "", withKey))
	wantLimited(t, call(one, http.MethodGet, "/api/traces", "", withKey), "60")
}

func TestEveryLimitedRouteAnswers429AndHasItsGroup(t *testing.T) {
	s, _ := limitedServer(t, 1, nil)
	// Each row uses up one group. A row that shares a group with an earlier row is limited at once.
	for _, tc := range []struct {
		method, path string
		shares       bool
	}{
		{method: http.MethodPost, path: "/api/events"},
		{method: http.MethodGet, path: "/api/events", shares: true},
		{method: http.MethodPost, path: "/notify"},
		{method: http.MethodPost, path: "/api/mcp"},
		{method: http.MethodGet, path: "/api/traces"},
		{method: http.MethodGet, path: "/api/traces/x", shares: true},
		{method: http.MethodPost, path: "/v1/notify"},
		{method: http.MethodPost, path: "/v1/rules"},
		{method: http.MethodDelete, path: "/v1/rules/x", shares: true},
		{method: http.MethodPut, path: "/v1/tenants/t/users/u/contact", shares: true},
		{method: http.MethodPost, path: "/v1/feedback", shares: true},
		{method: http.MethodPost, path: "/v1/learning/suggestions", shares: true},
		{method: http.MethodPost, path: "/v1/learning/suggestions/x/decision", shares: true},
	} {
		if !tc.shares {
			wantAllowed(t, call(s, tc.method, tc.path, `{}`, withKey))
		}
		rr := call(s, tc.method, tc.path, `{}`, withKey)
		if rr.Code != http.StatusTooManyRequests || rr.Header().Get("Retry-After") != "60" {
			t.Errorf("%s %s = %d %s, want 429", tc.method, tc.path, rr.Code, rr.Body.String())
		}
	}
	// The webhook has its own bucket, whatever the others used.
	if rr := webhook(s, "push", "d1", `{}`); rr.Code != http.StatusAccepted {
		t.Fatalf("webhook = %d %s", rr.Code, rr.Body.String())
	}
	wantLimited(t, webhook(s, "push", "d2", `{}`), "60")
}

func TestReadsOfV1AndTheProbesAreNeverLimited(t *testing.T) {
	s, _ := limitedServer(t, 1, nil)
	for i := 0; i < 5; i++ {
		for _, path := range []string{"/health", "/healthz", "/metrics", "/v1/rules?tenantId=t", "/v1/analytics/feedback?tenantId=t", "/events"} {
			if rr := call(s, http.MethodGet, path, "", withKey); rr.Code != http.StatusOK {
				t.Fatalf("GET %s = %d %s", path, rr.Code, rr.Body.String())
			}
		}
	}
}

func TestAWrongKeyIsRefusedBeforeTheLimitAndUsesNoTokens(t *testing.T) {
	s, _ := limitedServer(t, 1, nil)
	wrong := func(r *http.Request) { r.Header.Set("X-API-Key", "wrong") }
	for i := 0; i < 5; i++ {
		if rr := call(s, http.MethodPost, "/api/events", toolStep("a"), wrong); rr.Code != http.StatusUnauthorized {
			t.Fatalf("wrong key = %d", rr.Code)
		}
		if rr := call(s, http.MethodPost, "/webhooks/github", `{}`, func(r *http.Request) {
			r.Header.Set(githubEventHeader, "push")
			r.Header.Set(signatureHeader, "sha256=00")
		}); s.cfg.GitHubWebhookSecret != "" && rr.Code != http.StatusUnauthorized {
			t.Fatalf("bad signature = %d", rr.Code)
		}
	}
	wantAllowed(t, call(s, http.MethodPost, "/api/events", toolStep("a"), withKey))
	wantLimited(t, call(s, http.MethodPost, "/api/events", toolStep("b"), withKey), "60")
	if rr := call(s, http.MethodPost, "/api/events", toolStep("b"), wrong); rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong key with an empty bucket = %d, want 401", rr.Code)
	}
}

func TestABadWebhookSignatureUsesNoTokens(t *testing.T) {
	s, _ := limitedServer(t, 1, nil)
	s.cfg.GitHubWebhookSecret = "secret"
	for i := 0; i < 5; i++ {
		if rr := webhook(s, "push", "d1", `{}`); rr.Code != http.StatusUnauthorized {
			t.Fatalf("unsigned = %d, want 401", rr.Code)
		}
	}
	res, err := s.limiter.Allow(context.Background(), groupWebhook+"|"+callerGitHub)
	if err != nil || !res.Allowed {
		t.Fatalf("the webhook bucket must be full: %+v %v", res, err)
	}
}

// unreadable fails the test when a limited request's body is read.
type unreadable struct{ t *testing.T }

func (u unreadable) Read([]byte) (int, error) {
	u.t.Error("the body of a limited request was read")
	return 0, io.EOF
}

func TestALimitedRequestIsNeverReadStoredDedupedOrBudgeted(t *testing.T) {
	s, advance := limitedServer(t, 1, func(c *config.Config) { c.AttentionBudgetPerHour = 10 })
	budgetChecks := func() string {
		_, body := scrape(s)
		for _, line := range strings.Split(body, "\n") {
			if strings.HasPrefix(line, `attention_budget_checks_total{result="allowed"}`) {
				return line
			}
		}
		return ""
	}
	first := `{"id":"s1","eventType":"deploy.finished"}`
	second := `{"id":"s2","eventType":"deploy.failed"}`
	if rr := call(s, http.MethodPost, "/api/events", first, withKey); rr.Code != http.StatusAccepted {
		t.Fatalf("first = %d %s", rr.Code, rr.Body.String())
	}
	before := budgetChecks()
	for _, path := range []string{"/api/events", "/notify", "/api/mcp", "/v1/notify"} {
		call(s, http.MethodPost, path, `{}`, withKey) // use up the group
		rr := call(s, http.MethodPost, path, "", func(r *http.Request) {
			withKey(r)
			r.Body = io.NopCloser(unreadable{t})
		})
		wantLimited(t, rr, "60")
	}
	wantLimited(t, call(s, http.MethodPost, "/api/events", second, withKey), "60")
	stored, err := eventtest.All(context.Background(), s.eventRepo)
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored %d events, %v; want only the first", len(stored), err)
	}
	if after := budgetChecks(); after != before {
		t.Fatalf("budget charged for a refused request: %q, was %q", after, before)
	}
	// The refused event was never received, so the retry is new: not a duplicate, not merged.
	advance(time.Minute)
	rr := call(s, http.MethodPost, "/api/events", second, withKey)
	if rr.Code != http.StatusAccepted || strings.Contains(rr.Body.String(), `"status":"merged"`) {
		t.Fatalf("retry = %d %s", rr.Code, rr.Body.String())
	}
}

func TestEachCallerHasItsOwnBucket(t *testing.T) {
	s, _ := limitedServer(t, 1, nil)
	admin := signIn(t, s, adminEmail, adminPass)
	member := addMember(t, s, "member@example.test")
	as := func(sess session) func(*http.Request) {
		return func(r *http.Request) {
			r.AddCookie(sess.cookie)
			r.Header.Set(csrfHeader, sess.csrf)
		}
	}
	for _, edit := range []func(*http.Request){withKey, as(admin), as(member)} {
		wantAllowed(t, call(s, http.MethodGet, "/api/traces", "", edit))
		wantLimited(t, call(s, http.MethodGet, "/api/traces", "", edit), "60")
	}
	// A session does not reach /v1, and finds that out before it uses a token.
	for i := 0; i < 3; i++ {
		if rr := call(s, http.MethodPost, "/v1/notify", `{}`, as(admin)); rr.Code != http.StatusUnauthorized {
			t.Fatalf("session on /v1 = %d", rr.Code)
		}
	}
}

func TestAnonymousCallersShareABucket(t *testing.T) {
	s, _ := limitedServer(t, 1, func(c *config.Config) { c.APIKey, c.AllowUnauthenticated = "", true })
	var logs bytes.Buffer
	s.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	wantAllowed(t, call(s, http.MethodGet, "/api/traces", "", nil))
	wantLimited(t, call(s, http.MethodGet, "/api/traces", "", nil), "60")
	if !strings.Contains(logs.String(), `"principal_kind":"anonymous"`) {
		t.Fatalf("log: %s", logs.String())
	}
}

func TestARateLimitIsLoggedOnceAMinuteAndCounted(t *testing.T) {
	s, advance := limitedServer(t, 1, nil)
	var logs bytes.Buffer
	s.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	lines := func() (out []string) {
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, "request rate limited") {
				out = append(out, line)
			}
		}
		return out
	}
	for i := 0; i < 4; i++ {
		call(s, http.MethodGet, "/api/traces/secret-run", "", withKey)
	}
	got := lines()
	if len(got) != 1 || !strings.Contains(got[0], `"route":"/api/traces"`) || !strings.Contains(got[0], `"principal_kind":"service"`) {
		t.Fatalf("log lines: %v", got)
	}
	if strings.Contains(got[0], testAPIKey) || strings.Contains(got[0], "secret-run") {
		t.Fatalf("the line holds a key or a path: %s", got[0])
	}
	advance(time.Minute)
	call(s, http.MethodGet, "/api/traces", "", withKey)
	call(s, http.MethodGet, "/api/traces", "", withKey)
	if n := len(lines()); n != 2 {
		t.Fatalf("%d log lines after a minute, want 2", n)
	}
	if _, body := scrape(s); !strings.Contains(body, `http_rate_limited_total{route="/api/traces"} 4`+"\n") {
		t.Fatalf("metric missing:\n%s", body)
	}
}

type brokenLimiter struct{}

func (brokenLimiter) Allow(context.Context, string) (ratelimit.Result, error) {
	return ratelimit.Result{}, errors.New("down")
}

func TestABrokenLimiterLetsRequestsThrough(t *testing.T) {
	s := newAuthServer(t, nil)
	s.limiter = brokenLimiter{}
	wantAllowed(t, call(s, http.MethodPost, "/api/events", toolStep("a"), withKey))
}

// The sacred invariant: a critical event from a credential within its limit is delivered
// inline, inside the request, however hard the other groups are flooded.
func TestCriticalEventWithinItsLimitIsDeliveredInlineDuringAFlood(t *testing.T) {
	s, advance := limitedServer(t, 2, nil)
	provider := &countingProvider{}
	s.eventPipeline = pipeline.New(
		policy.NewEngine(policy.DefaultRules()),
		delivery.NewService(provider),
		s.eventRepo.(pipeline.EventStore),
		pipeline.Config{DefaultEmailRecipients: []string{"oncall@example.test"}},
	)
	for i := 0; i < 50; i++ {
		call(s, http.MethodPost, "/api/events", `{"eventType":"tool.call.failed"}`, withKey)
		call(s, http.MethodPost, "/notify", `{}`, withKey)
	}
	wantLimited(t, call(s, http.MethodPost, "/api/events", toolStep("late"), withKey), "30")
	before := provider.sends

	critical := func(id string) *httptest.ResponseRecorder {
		return webhook(s, "security_advisory", id, securityPayload)
	}
	for i, id := range []string{"sec-1", "sec-2"} {
		rr := critical(id)
		if rr.Code != http.StatusAccepted || !strings.Contains(rr.Body.String(), `"attentionClass":"critical"`) ||
			!strings.Contains(rr.Body.String(), `"status":"sent"`) {
			t.Fatalf("critical %d = %d %s", i+1, rr.Code, rr.Body.String())
		}
		// No dispatcher or worker runs here, so a send that already happened was inline.
		if provider.sends != before+i+1 {
			t.Fatalf("sends = %d, want %d", provider.sends, before+i+1)
		}
	}

	// Over its own limit a critical event is refused like any request (owner decision F1-5).
	// Nothing is stored or sent, so the sender's retry delivers it.
	wantLimited(t, critical("sec-3"), "30")
	if state, err := s.eventRepo.(pipeline.EventStore).Lookup(context.Background(), "github-security_advisory-sec-3"); err != nil || state != event.ReservationAbsent {
		t.Fatalf("state of a refused event = %v, %v", state, err)
	}
	advance(30 * time.Second)
	if rr := critical("sec-3"); rr.Code != http.StatusAccepted || provider.sends != before+3 {
		t.Fatalf("retry = %d %s, sends %d", rr.Code, rr.Body.String(), provider.sends)
	}
}

// A limiter that fails must not stop an alert: the critical event is still sent inline.
func TestABrokenLimiterDeliversACriticalEventInline(t *testing.T) {
	s := newAuthServer(t, nil)
	s.limiter = brokenLimiter{}
	provider := &countingProvider{}
	s.eventPipeline = pipeline.New(
		policy.NewEngine(policy.DefaultRules()),
		delivery.NewService(provider),
		s.eventRepo.(pipeline.EventStore),
		pipeline.Config{DefaultEmailRecipients: []string{"oncall@example.test"}},
	)

	rr := webhook(s, "security_advisory", "sec-broken", securityPayload)
	if rr.Code != http.StatusAccepted || !strings.Contains(rr.Body.String(), `"attentionClass":"critical"`) ||
		!strings.Contains(rr.Body.String(), `"status":"sent"`) {
		t.Fatalf("= %d %s", rr.Code, rr.Body.String())
	}
	// No dispatcher or worker runs here, so a send that already happened was inline.
	if provider.sends != 1 {
		t.Fatalf("sends = %d, want 1", provider.sends)
	}
}

// A caller's last token is enough for a critical event on each ingest route that can make one
// from the caller's own words.
func TestCriticalEventOnItsLastTokenIsDeliveredInlineOnEveryIngestRoute(t *testing.T) {
	critical := func(source string) policy.Rule {
		return policy.Rule{Name: source, Locked: true, When: policy.RuleCondition{Source: source},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "page"}}
	}
	e := newNotifyEnv(t, nil)
	e.setUpTaskify(t)
	provider := &countingProvider{}
	e.s.eventPipeline = pipeline.New(
		policy.NewEngine([]policy.Rule{critical("agent"), critical("taskify")}),
		delivery.NewService(provider),
		e.s.eventRepo.(pipeline.EventStore),
		pipeline.Config{DefaultEmailRecipients: []string{workspaceAdr}},
	).WithTenants(pipeline.Tenants{Contacts: e.s.contacts, EmailConfigured: true})
	e.s.appNotify = appnotify.NewService(e.s.eventPipeline, nil)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	e.s.limiter = ratelimit.NewMemoryLimiter(2, func() time.Time { return now })

	for _, tc := range []struct{ path, body, sent string }{
		{"/api/events", toolStep("last-token"), `"status":"sent"`},
		{"/v1/notify", notifyBody("last-token", "task.assigned", nil), `"decisionStatus":"sent"`},
	} {
		// The first token goes on a request that is refused for its body and sends nothing.
		wantAllowed(t, call(e.s, http.MethodPost, tc.path, `{}`, withBearer))
		before := provider.sends
		rr := call(e.s, http.MethodPost, tc.path, tc.body, withBearer)
		if rr.Code != http.StatusAccepted || !strings.Contains(rr.Body.String(), `"attentionClass":"critical"`) ||
			!strings.Contains(rr.Body.String(), tc.sent) {
			t.Fatalf("%s = %d %s", tc.path, rr.Code, rr.Body.String())
		}
		if provider.sends != before+1 {
			t.Fatalf("%s: sends = %d, want %d", tc.path, provider.sends, before+1)
		}
		wantLimited(t, call(e.s, http.MethodPost, tc.path, `{}`, withBearer), "30") // that was the last token
	}
}
