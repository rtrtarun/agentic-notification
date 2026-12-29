package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

// seedWorkspaceEvent stores one agent step of tenant, with a run, a thread and a decision, so it
// shows on every console read.
func seedWorkspaceEvent(t *testing.T, s *Server, id, tenant string, at time.Time) {
	t.Helper()
	err := s.eventRepo.Save(context.Background(), event.Event{
		ID: id, Source: "agent", EventType: "step", TenantID: tenant, TraceID: "run-" + id,
		ThreadID: "shared", Repository: "acme/repo", AgentName: "planner",
		AttentionClass: event.AttentionStandard, CreatedAt: at,
		DecisionState: &event.DecisionState{Status: event.DecisionSent, Reason: "rule"}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// workspaceReadIsolation is the two-workspace test of milestone 50d. Workspaces A and B and the
// deployment's own workspace each have one event. Each caller sees only its own event on every
// read that a workspace may use, and the id of another workspace's event answers 404.
func workspaceReadIsolation(t *testing.T, s *Server) {
	t.Helper()
	ctx := context.Background()
	orgA, _, keyA := newWorkspace(t, s, "Acme")
	orgB, _, keyB := newWorkspace(t, s, "Beta")
	tenantOf := func(org string) string {
		tn, err := s.orgs.ConsoleTenant(ctx, org)
		if err != nil {
			t.Fatal(err)
		}
		return tn.ID
	}
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	seedWorkspaceEvent(t, s, "evt-default", "", at)
	seedWorkspaceEvent(t, s, "evt-a", tenantOf(orgA), at.Add(time.Second))
	seedWorkspaceEvent(t, s, "evt-b", tenantOf(orgB), at.Add(2*time.Second))

	callers := []struct {
		name   string
		auth   func(*http.Request)
		mine   string
		others []string
	}{
		{"deployment", withKey, "evt-default", []string{"evt-a", "evt-b"}},
		{"workspace A", withWorkspaceKey(keyA), "evt-a", []string{"evt-default", "evt-b"}},
		{"workspace B", withWorkspaceKey(keyB), "evt-b", []string{"evt-default", "evt-a"}},
	}
	for _, c := range callers {
		t.Run(c.name, func(t *testing.T) {
			for _, path := range []string{
				"/events", apiEventsPath, tracesPrefix, "/api/notifications",
				"/api/notifications/" + c.mine, tracesPrefix + "/run-" + c.mine,
			} {
				rr := call(s, http.MethodGet, path, "", c.auth)
				body := rr.Body.String()
				if rr.Code != http.StatusOK || !strings.Contains(body, c.mine) {
					t.Errorf("GET %s = %d, want 200 with %s: %s", path, rr.Code, c.mine, body)
				}
				for _, other := range c.others {
					if strings.Contains(body, other) {
						t.Errorf("GET %s shows %s of another workspace: %s", path, other, body)
					}
				}
			}
			rr := call(s, http.MethodGet, "/api/analytics?range=7d", "", c.auth)
			if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"events":1,`) {
				t.Errorf("analytics = %d %s, want one notification", rr.Code, rr.Body.String())
			}
			for _, other := range c.others {
				for _, path := range []string{"/api/notifications/" + other, tracesPrefix + "/run-" + other} {
					if rr := call(s, http.MethodGet, path, "", c.auth); rr.Code != http.StatusNotFound {
						t.Errorf("GET %s = %d %s, want 404", path, rr.Code, rr.Body.String())
					}
				}
			}
		})
	}
	t.Run("a workspace writes only its own rows", func(t *testing.T) {
		for _, c := range []struct{ method, path, body string }{
			{http.MethodDelete, "/api/notifications/evt-b", ""},
			{http.MethodPatch, "/api/notifications/evt-default", `{"read":true}`},
			{http.MethodPost, "/api/notifications/evt-b/acknowledge", ""},
		} {
			if rr := call(s, c.method, c.path, c.body, withWorkspaceKey(keyA)); rr.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d %s, want 404", c.method, c.path, rr.Code, rr.Body.String())
			}
		}
		for _, c := range []struct{ method, path string }{
			{http.MethodPost, "/events"},
			{http.MethodPost, "/api/notifications/evt-a/read"},
			{http.MethodPut, "/api/notifications/evt-a"},
		} {
			if rr := call(s, c.method, c.path, `{}`, withWorkspaceKey(keyA)); rr.Code != http.StatusForbidden {
				t.Errorf("%s %s = %d, want 403", c.method, c.path, rr.Code)
			}
		}
		if rr := call(s, http.MethodPost, "/api/notifications/mark-all-read", "", withWorkspaceKey(keyA)); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"changed":1`) {
			t.Errorf("mark all read = %d %s, want one row of workspace A", rr.Code, rr.Body.String())
		}
		for _, c := range []struct {
			auth func(*http.Request)
			id   string
		}{{withKey, "evt-default"}, {withWorkspaceKey(keyB), "evt-b"}} {
			rr := call(s, http.MethodGet, "/api/notifications/"+c.id, "", c.auth)
			if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"read":false`) {
				t.Errorf("after A marked all read, %s = %d %s, want unread", c.id, rr.Code, rr.Body.String())
			}
		}
	})
}

func TestWorkspacesSeeOnlyTheirOwnRows(t *testing.T) {
	workspaceReadIsolation(t, hostedServer(t))
}

func TestWorkspaceRoute(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodGet, workspacePath, true},
		{http.MethodGet, "/events", true},
		{http.MethodHead, "/events", true},
		{http.MethodGet, "/api/notifications/abc", true},
		{http.MethodGet, "/api/traces/run-1", true},
		{http.MethodGet, "/api/analytics", true},
		{http.MethodGet, "/api/notifications/abc/read", false},
		{http.MethodGet, "/api/notifications/", false},
		{http.MethodGet, "/api/activity", false},
		{http.MethodGet, "/api/stream", false},
		{http.MethodGet, "/api/deliveries", false},
		{http.MethodGet, "/api/audit", false},
		{http.MethodPost, "/events", false},
		{http.MethodPost, apiEventsPath, true},
		{http.MethodPost, "/api/notifications/mark-all-read", true},
		{http.MethodPost, "/api/notifications/bulk-actions", true},
		{http.MethodDelete, "/api/notifications/abc", true},
		{http.MethodPatch, "/api/notifications/abc", true},
		{http.MethodPost, "/api/notifications/abc/acknowledge", true},
		{http.MethodPost, "/api/notifications/abc/resolve", true},
		{http.MethodPost, "/api/notifications/abc/snooze", true},
		{http.MethodPost, "/api/notifications/abc/read", false},
		{http.MethodPost, "/api/notifications/abc", false},
		{http.MethodPost, "/api/notifications/", false},
		{http.MethodPost, "/api/notifications//acknowledge", false},
		{http.MethodPost, "/api/notifications/abc/acknowledge/x", false},
		{http.MethodPatch, "/api/notifications/mark-all-read/x", false},
		{http.MethodPut, "/api/notifications/abc", false},
		{http.MethodPost, "/api/rules", false},
		{http.MethodPost, "/api/notifications/abc/snooze/", false},
	} {
		if got := workspaceRoute(c.method, c.path); got != c.want {
			t.Errorf("workspaceRoute(%s %s) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}
