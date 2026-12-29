package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/config"
)

// newSignupServer is a hosted deployment with Google-style single sign-on and open sign-up for
// limit people. People of corp.com belong to the deployment's own workspace.
func newSignupServer(t *testing.T, p *idp, limit int, mutate func(*config.Config)) *Server {
	t.Helper()
	s := newAuthServer(t, func(c *config.Config) {
		c.OIDCIssuer, c.OIDCName, c.OIDCClientID, c.OIDCClientSecret = p.srv.URL, "Google", "client-1", "shh"
		c.PublicURL, c.ConsoleURL, c.OIDCAllowedDomains = "https://svc.test", "http://console.test/", []string{"corp.com"}
		c.AuthSecret, c.HostedMode, c.HostedSignupLimit = "test-secret", true, limit
		if mutate != nil {
			mutate(c)
		}
	})
	s.oidc.WithHTTPClient(p.srv.Client())
	return s
}

// signInWithIdP finishes single sign-on as email and returns the session, or a zero session
// and the outcome word of the redirect.
func signInWithIdP(t *testing.T, s *Server, p *idp, email string) (session, string) {
	t.Helper()
	p.email, p.sub = email, "sub-"+email
	rr := finishSSO(t, s, p)
	if rr.Code != http.StatusFound {
		t.Fatalf("callback for %s = %d %s", email, rr.Code, rr.Body.String())
	}
	sc := cookieNamed(rr, sessionCookie)
	if sc == nil {
		_, outcome, _ := strings.Cut(rr.Header().Get("Location"), "?signin=")
		return session{}, outcome
	}
	me := call(s, http.MethodGet, "/api/auth/me", "", func(r *http.Request) { r.AddCookie(sc) })
	var body struct {
		CSRF string `json:"csrfToken"`
	}
	_ = json.Unmarshal(me.Body.Bytes(), &body)
	return session{cookie: sc, csrf: body.CSRF}, ""
}

// tenantOfSession returns the console tenant of the workspace of a signed-in person.
func tenantOfSession(t *testing.T, s *Server, se session) string {
	t.Helper()
	rr := call(s, http.MethodGet, workspacePath, "", se.apply(false))
	var ws struct {
		OrgID  string `json:"orgId"`
		Hosted bool   `json:"hosted"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &ws); err != nil || rr.Code != http.StatusOK || !ws.Hosted {
		t.Fatalf("workspace = %d %s", rr.Code, rr.Body.String())
	}
	tn, err := s.orgs.ConsoleTenant(context.Background(), ws.OrgID)
	if err != nil {
		t.Fatal(err)
	}
	return tn.ID
}

// openSignupIsolation is the sign-up test of the MVP path, step 3. Two people sign up with
// single sign-on. Each gets a workspace of their own and sees only its rows. A person of the
// deployment still sees the deployment's rows. Over the limit, nobody new gets an account.
func openSignupIsolation(t *testing.T, s *Server, p *idp) {
	t.Helper()
	ctx := context.Background()
	if status := call(s, http.MethodGet, "/api/auth/status", "", nil).Body.String(); !strings.Contains(status, `"hostedSignup":true`) {
		t.Fatalf("status = %s", status)
	}
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	seedWorkspaceEvent(t, s, "evt-default", "", at)

	ann, outcome := signInWithIdP(t, s, p, "ann@gmail.com")
	if outcome != "" {
		t.Fatalf("ann sign-up outcome = %q", outcome)
	}
	bob, outcome := signInWithIdP(t, s, p, "bob@gmail.com")
	if outcome != "" {
		t.Fatalf("bob sign-up outcome = %q", outcome)
	}
	annTenant, bobTenant := tenantOfSession(t, s, ann), tenantOfSession(t, s, bob)
	if annTenant == bobTenant {
		t.Fatalf("two people share the workspace %s", annTenant)
	}
	seedWorkspaceEvent(t, s, "evt-ann", annTenant, at.Add(time.Second))
	seedWorkspaceEvent(t, s, "evt-bob", bobTenant, at.Add(2*time.Second))

	me := call(s, http.MethodGet, "/api/auth/me", "", ann.apply(false)).Body.String()
	if !strings.Contains(me, `"workspace":{`) || !strings.Contains(me, `"name":"ann@gmail.com"`) || !strings.Contains(me, `"role":"owner"`) {
		t.Fatalf("me of ann = %s", me)
	}

	corp, outcome := signInWithIdP(t, s, p, "dev@corp.com")
	if outcome != "" {
		t.Fatalf("deployment person outcome = %q", outcome)
	}
	if me := call(s, http.MethodGet, "/api/auth/me", "", corp.apply(false)).Body.String(); strings.Contains(me, `"workspace"`) {
		t.Fatalf("a person of the deployment got a workspace: %s", me)
	}

	for _, c := range []struct {
		name   string
		se     session
		mine   string
		others []string
	}{
		{"ann", ann, "evt-ann", []string{"evt-default", "evt-bob"}},
		{"bob", bob, "evt-bob", []string{"evt-default", "evt-ann"}},
		{"deployment person", corp, "evt-default", []string{"evt-ann", "evt-bob"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, path := range []string{"/events", apiEventsPath, tracesPrefix, "/api/notifications", "/api/notifications/" + c.mine} {
				rr := call(s, http.MethodGet, path, "", c.se.apply(false))
				body := rr.Body.String()
				if rr.Code != http.StatusOK || !strings.Contains(body, c.mine) {
					t.Errorf("GET %s = %d, want 200 with %s: %s", path, rr.Code, c.mine, body)
				}
				for _, other := range c.others {
					if strings.Contains(body, other) {
						t.Errorf("GET %s shows %s of another workspace", path, other)
					}
				}
			}
			for _, other := range c.others {
				if rr := call(s, http.MethodGet, "/api/notifications/"+other, "", c.se.apply(false)); rr.Code != http.StatusNotFound {
					t.Errorf("GET another workspace's notification = %d, want 404", rr.Code)
				}
			}
		})
	}

	t.Run("a hosted person reaches nothing else", func(t *testing.T) {
		for _, c := range []struct{ method, path string }{
			{http.MethodGet, usersPrefix}, {http.MethodGet, "/api/audit"}, {http.MethodGet, orgsPrefix},
			{http.MethodGet, "/api/stream"}, {http.MethodGet, "/api/activity"}, {http.MethodGet, rulesPrefix},
			{http.MethodGet, mePreferencesPath}, {http.MethodPost, rulesPrefix},
			{http.MethodPost, "/api/notifications/evt-ann/read"}, {http.MethodPost, "/events"},
		} {
			if rr := call(s, c.method, c.path, `{}`, ann.apply(true)); rr.Code != http.StatusForbidden {
				t.Errorf("%s %s = %d %s, want 403", c.method, c.path, rr.Code, rr.Body.String())
			}
		}
	})

	t.Run("a hosted person acts only on their own notifications", func(t *testing.T) {
		if rr := call(s, http.MethodPost, "/api/notifications/evt-bob/acknowledge", "", ann.apply(true)); rr.Code != http.StatusNotFound {
			t.Errorf("ann acknowledges bob's event = %d %s, want 404", rr.Code, rr.Body.String())
		}
		if rr := call(s, http.MethodPost, "/api/notifications/evt-ann/acknowledge", "", ann.apply(true)); rr.Code != http.StatusOK {
			t.Errorf("ann acknowledges their own event = %d %s, want 200", rr.Code, rr.Body.String())
		}
		if rr := call(s, http.MethodPost, "/api/notifications/evt-ann/acknowledge", "", ann.apply(false)); rr.Code != http.StatusForbidden {
			t.Errorf("a write with no CSRF token = %d, want 403", rr.Code)
		}
	})

	t.Run("the owner makes a key and an agent sends events with it", func(t *testing.T) {
		rr := call(s, http.MethodPost, workspaceKeysPath, `{"name":"laptop"}`, ann.apply(true))
		var k struct{ ID, Key string }
		_ = json.Unmarshal(rr.Body.Bytes(), &k)
		if rr.Code != http.StatusCreated || k.Key == "" {
			t.Fatalf("make a key = %d %s", rr.Code, rr.Body.String())
		}
		agent := withWorkspaceKey(k.Key)
		code, out := postStep(t, s, agent, `{"id":"from-agent","source":"agent","eventType":"tool.call.failed"}`)
		id, _ := out["eventId"].(string)
		if code != http.StatusAccepted || id == "" {
			t.Fatalf("agent posts = %d %v", code, out)
		}
		if body := call(s, http.MethodGet, "/api/notifications", "", ann.apply(false)).Body.String(); !strings.Contains(body, id) {
			t.Errorf("ann does not see the event of their agent: %s", body)
		}
		for _, other := range []session{bob, corp} {
			if body := call(s, http.MethodGet, "/api/notifications", "", other.apply(false)).Body.String(); strings.Contains(body, id) {
				t.Errorf("another person sees ann's event: %s", body)
			}
		}
		// A key never manages keys; nobody else reaches ann's keys.
		for _, c := range []struct {
			name, method, path string
			auth               func(*http.Request)
			want               int
		}{
			{"the key lists keys", http.MethodGet, workspaceKeysPath, agent, http.StatusForbidden},
			{"the key makes a key", http.MethodPost, workspaceKeysPath, agent, http.StatusForbidden},
			{"a deployment person", http.MethodGet, workspaceKeysPath, corp.apply(false), http.StatusForbidden},
			{"bob revokes ann's key", http.MethodDelete, workspaceKeysPath + "/" + k.ID, bob.apply(true), http.StatusNotFound},
			{"no CSRF token", http.MethodPost, workspaceKeysPath, ann.apply(false), http.StatusForbidden},
		} {
			if rr := call(s, c.method, c.path, `{"name":"x"}`, c.auth); rr.Code != c.want {
				t.Errorf("%s = %d %s, want %d", c.name, rr.Code, rr.Body.String(), c.want)
			}
		}
		if body := call(s, http.MethodGet, workspaceKeysPath, "", bob.apply(false)).Body.String(); strings.Contains(body, k.ID) {
			t.Errorf("bob lists ann's key: %s", body)
		}
		for i := 1; i < maxWorkspaceKeys; i++ {
			if rr := call(s, http.MethodPost, workspaceKeysPath, `{"name":"more"}`, ann.apply(true)); rr.Code != http.StatusCreated {
				t.Fatalf("key %d = %d %s", i+1, rr.Code, rr.Body.String())
			}
		}
		if rr := call(s, http.MethodPost, workspaceKeysPath, `{"name":"one too many"}`, ann.apply(true)); rr.Code != http.StatusConflict {
			t.Errorf("key over the limit = %d %s, want 409", rr.Code, rr.Body.String())
		}
		if rr := call(s, http.MethodDelete, workspaceKeysPath+"/"+k.ID, "", ann.apply(true)); rr.Code != http.StatusNoContent {
			t.Fatalf("revoke = %d %s", rr.Code, rr.Body.String())
		}
		if code, _ := postStep(t, s, agent, `{"source":"agent","eventType":"tool.call.failed"}`); code != http.StatusUnauthorized {
			t.Errorf("a revoked key posts = %d, want 401", code)
		}
	})

	// Over the limit, a new person gets no account and no session.
	if se, outcome := signInWithIdP(t, s, p, "carl@gmail.com"); outcome != "closed" || se.cookie != nil {
		t.Fatalf("sign-up over the limit: outcome %q", outcome)
	}
	if _, err := s.accounts.UserByEmail(ctx, "carl@gmail.com"); err == nil {
		t.Fatal("a refused sign-up saved an account")
	}
	// People who signed up can still sign in at the limit.
	if _, outcome := signInWithIdP(t, s, p, "ann@gmail.com"); outcome != "" {
		t.Fatalf("ann sign-in at the limit: outcome %q", outcome)
	}

	// A suspended workspace stops its people at once, and they never fall back to the deployment.
	orgID := func() string {
		var ws struct {
			OrgID string `json:"orgId"`
		}
		_ = json.Unmarshal(call(s, http.MethodGet, workspacePath, "", ann.apply(false)).Body.Bytes(), &ws)
		return ws.OrgID
	}()
	if rr := call(s, http.MethodPatch, orgsPrefix+"/"+orgID, `{"status":"suspended"}`, withKey); rr.Code != http.StatusOK {
		t.Fatalf("suspend = %d %s", rr.Code, rr.Body.String())
	}
	for _, path := range []string{"/api/auth/me", "/events"} {
		if rr := call(s, http.MethodGet, path, "", ann.apply(false)); rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "suspended") {
			t.Errorf("GET %s of a suspended workspace = %d %s", path, rr.Code, rr.Body.String())
		}
	}
	if rr := call(s, http.MethodGet, "/events", "", bob.apply(false)); rr.Code != http.StatusOK {
		t.Errorf("another workspace stopped too: %d", rr.Code)
	}

	// The session routes of a hosted person work.
	if rr := call(s, http.MethodPost, "/api/auth/logout", "", bob.apply(true)); rr.Code != http.StatusNoContent {
		t.Fatalf("logout = %d %s", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodGet, "/api/auth/me", "", bob.apply(false)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout = %d", rr.Code)
	}
}

func TestOpenSignupGivesEachPersonTheirOwnWorkspace(t *testing.T) {
	p := newIdP(t)
	openSignupIsolation(t, newSignupServer(t, p, 2, nil), p)
}

func TestOpenSignupNeedsHostedModeAndSingleSignOn(t *testing.T) {
	p := newIdP(t)
	off := newSignupServer(t, p, 100, func(c *config.Config) { c.HostedMode = false })
	if status := call(off, http.MethodGet, "/api/auth/status", "", nil).Body.String(); !strings.Contains(status, `"hostedSignup":false`) {
		t.Fatalf("status = %s", status)
	}
	if _, outcome := signInWithIdP(t, off, p, "ann@gmail.com"); outcome != "denied" {
		t.Fatalf("hosted mode off: outcome %q, want denied", outcome)
	}
	noSSO := newAuthServer(t, func(c *config.Config) { c.HostedMode = true })
	if noSSO.auth.OpenSignupEnabled() {
		t.Fatal("open sign-up is on without single sign-on")
	}
}

func TestOpenSignupLimitZeroClosesSignUp(t *testing.T) {
	p := newIdP(t)
	s := newSignupServer(t, p, 0, nil)
	if _, outcome := signInWithIdP(t, s, p, "ann@gmail.com"); outcome != "closed" {
		t.Fatalf("limit 0: outcome %q, want closed", outcome)
	}
	if users, _ := s.auth.Users(context.Background()); len(users) != 1 {
		t.Fatalf("users = %+v, want only the admin", users)
	}
}

func TestWorkspaceSessionRoute(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodGet, "/events", true},
		{http.MethodGet, authPrefix + "/me", true},
		{http.MethodPost, authPrefix + "/logout", true},
		{http.MethodPost, authPrefix + "/password", true},
		{http.MethodPost, authPrefix + "/me", false},
		{http.MethodGet, authPrefix + "/logout", false},
		{http.MethodGet, usersPrefix, false},
		{http.MethodPost, "/events", false},
	} {
		if got := workspaceSessionRoute(c.method, c.path); got != c.want {
			t.Errorf("workspaceSessionRoute(%s %s) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}
