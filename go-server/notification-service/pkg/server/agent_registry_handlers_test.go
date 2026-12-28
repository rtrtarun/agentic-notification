package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/agents"
	"github.com/agentpulse/notification-service/pkg/event"
)

func listAgents(t *testing.T, s *Server) []agents.Entry {
	t.Helper()
	rr := call(s, http.MethodGet, "/api/agents", "", withKey)
	var body struct {
		Agents []agents.Entry `json:"agents"`
	}
	if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &body) != nil || body.Agents == nil {
		t.Fatalf("list = %d %s", rr.Code, rr.Body.String())
	}
	return body.Agents
}

func TestAgentRegistryRolesAndCSRF(t *testing.T) {
	s := newAuthServer(t, nil)
	member := addMember(t, s, "member@corp.com")
	admin := signIn(t, s, adminEmail, adminPass)

	if rr := call(s, http.MethodGet, "/api/agents", "", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("no credential = %d", rr.Code)
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		if rr := call(s, method, "/api/agents/bot", `{}`, member.apply(true)); rr.Code != http.StatusForbidden {
			t.Errorf("member %s = %d, want 403", method, rr.Code)
		}
		if rr := call(s, method, "/api/agents/bot", `{}`, admin.apply(false)); rr.Code != http.StatusForbidden {
			t.Errorf("admin %s without CSRF = %d, want 403", method, rr.Code)
		}
	}
	if len(listAgents(t, s)) != 0 {
		t.Fatal("a refused request registered an agent")
	}
	if rr := call(s, http.MethodPut, "/api/agents/bot", `{"owner":"sam"}`, admin.apply(true)); rr.Code != http.StatusCreated {
		t.Fatalf("admin register = %d %s", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodGet, "/api/agents/bot", "", member.apply(false)); rr.Code != http.StatusOK {
		t.Fatalf("member read = %d", rr.Code)
	}
	if rr := call(s, http.MethodDelete, "/api/agents/bot", "", admin.apply(true)); rr.Code != http.StatusNoContent {
		t.Fatalf("admin delete = %d", rr.Code)
	}
}

func TestAgentRegistryAnswers(t *testing.T) {
	s := newAuthServer(t, nil)
	for _, tc := range []struct {
		method, path, body string
		status             int
		contains           string
	}{
		{http.MethodPut, "/api/agents/team%2Fbot", `{"team":"ops","description":"deploys"}`, 201, `"name":"team/bot"`},
		{http.MethodPut, "/api/agents/team%2Fbot", `{"status":"retired"}`, 200, `"team":"ops"`},
		{http.MethodGet, "/api/agents/team%2Fbot", "", 200, `"description":"deploys"`},
		{http.MethodPut, "/api/agents/x", `{"status":"gone"}`, 400, "status must be"},
		{http.MethodPut, "/api/agents/" + strings.Repeat("a", 101), `{}`, 400, "name must have"},
		{http.MethodPut, "/api/agents/x", `nope`, 400, errInvalidPayload},
		{http.MethodGet, "/api/agents/x", "", 404, "agent not found"},
		{http.MethodDelete, "/api/agents/x", "", 404, "agent not found"},
		{http.MethodPost, "/api/agents", `{}`, 405, errMethod},
		{http.MethodPost, "/api/agents/x", `{}`, 405, errMethod},
		{http.MethodGet, "/api/agents/", "", 200, `"agents":[`},
	} {
		rr := call(s, tc.method, tc.path, tc.body, withKey)
		if rr.Code != tc.status || !strings.Contains(rr.Body.String(), tc.contains) {
			t.Errorf("%s %s = %d %s, want %d with %q", tc.method, tc.path, rr.Code, rr.Body.String(), tc.status, tc.contains)
		}
	}
	if got := routeLabel("/api/agents/team/bot"); got != agentsPrefix {
		t.Errorf("metric label = %q", got)
	}
}

// The registry is only descriptive: a critical step of an unregistered or retired agent is sent
// inline, as before.
func TestCriticalStepIsSentInlineWhateverTheRegistrySays(t *testing.T) {
	s := newAuthServer(t, nil)
	rule := `{"name":"agent critical","when":{"source":"agent","payloadMatch":[{"field":"severity","value":"critical"}]},"then":{"attentionClass":"critical","reason":"critical step"}}`
	if rr := call(s, http.MethodPost, "/api/rules", rule, withKey); rr.Code != http.StatusCreated {
		t.Fatalf("rule = %d %s", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodPut, "/api/agents/old-bot", `{"status":"retired"}`, withKey); rr.Code != http.StatusCreated {
		t.Fatalf("register = %d", rr.Code)
	}
	for _, agent := range []string{"unregistered-bot", "old-bot"} {
		rr := call(s, http.MethodPost, "/api/events", `{"eventType":"agent.approval.needed","severity":"critical","agentName":"`+agent+`"}`, withKey)
		var body struct {
			Class    string                  `json:"attentionClass"`
			Decision struct{ Status string } `json:"decisionState"`
		}
		if rr.Code != http.StatusAccepted || json.Unmarshal(rr.Body.Bytes(), &body) != nil || body.Class != event.AttentionCritical || body.Decision.Status != "sent" {
			t.Fatalf("%s: %d %s", agent, rr.Code, rr.Body.String())
		}
	}
	list := listAgents(t, s)
	if len(list) != 2 || !list[0].Registered || list[1].Registered || list[1].WorstClass24h != "critical" || list[1].Steps24h != 1 {
		t.Fatalf("list = %+v", list)
	}
}
