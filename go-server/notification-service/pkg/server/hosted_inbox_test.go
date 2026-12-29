package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

// postStep sends one agent step with a key and returns the answer.
func postStep(t *testing.T, s *Server, auth func(*http.Request), body string) (int, map[string]any) {
	t.Helper()
	rr := call(s, http.MethodPost, apiEventsPath, body, auth)
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr.Code, out
}

// hostedPipelineIsolation is the test of the MVP path, step 4. Two workspaces send events with
// the same ids. Each event goes through the deployment's rules to the inbox of its own workspace
// only, and each workspace acts only on its own notifications.
func hostedPipelineIsolation(t *testing.T, s *Server) {
	t.Helper()
	ctx := context.Background()
	s.policyEngine.SetRules([]policy.Rule{
		{Name: "star", When: policy.RuleCondition{Source: "agent", EventType: "star"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionBackground, Reason: "social"}},
		{Name: "advisory", Locked: true, When: policy.RuleCondition{Source: "agent", EventType: "security_advisory"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "vulnerability"}},
	})
	orgA, _, keyA := newWorkspace(t, s, "Acme")
	orgB, _, keyB := newWorkspace(t, s, "Beta")
	a, b := withWorkspaceKey(keyA), withWorkspaceKey(keyB)
	tenantOf := func(org string) string {
		tn, err := s.orgs.ConsoleTenant(ctx, org)
		if err != nil {
			t.Fatal(err)
		}
		return tn.ID
	}
	idA := tenant.EventID(tenantOf(orgA), "step-1")
	idB := tenant.EventID(tenantOf(orgB), "step-1")
	critical := `{"id":"step-1","source":"agent","eventType":"security_advisory","traceId":"run-1"}`

	code, out := postStep(t, s, a, critical)
	if code != http.StatusAccepted || out["eventId"] != idA || out["attentionClass"] != event.AttentionCritical {
		t.Fatalf("A posts = %d %v, want 202, id %s, critical", code, out, idA)
	}
	if state, _ := out["decisionState"].(map[string]any); state["status"] != event.DecisionSent {
		t.Fatalf("A's critical event = %v, want sent to the inbox", out["decisionState"])
	}
	if code, out = postStep(t, s, b, critical); code != http.StatusAccepted || out["eventId"] != idB {
		t.Fatalf("B posts the same id = %d %v, want 202 with its own id %s", code, out, idB)
	}
	if code, out = postStep(t, s, a, critical); code != http.StatusOK || out["status"] != "duplicate" {
		t.Fatalf("A posts again = %d %v, want 200 duplicate", code, out)
	}
	if code, _ = postStep(t, s, a, `{"id":"step-2","source":"agent","eventType":"star","traceId":"run-1","parentEventId":"step-1"}`); code != http.StatusAccepted {
		t.Fatalf("A posts a background step = %d", code)
	}
	// The child step keeps its link to the parent inside the workspace.
	rr := call(s, http.MethodGet, tracesPrefix+"/run-1", "", a)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"parentEventId":"`+idA+`"`) {
		t.Fatalf("A's trace = %d %s, want the parent %s", rr.Code, rr.Body.String(), idA)
	}

	for _, c := range []struct {
		name   string
		auth   func(*http.Request)
		mine   []string
		others []string
	}{
		{"workspace A", a, []string{idA}, []string{idB}},
		{"workspace B", b, []string{idB}, []string{idA}},
		{"deployment", withKey, nil, []string{idA, idB}},
	} {
		rr := call(s, http.MethodGet, "/api/notifications", "", c.auth)
		body := rr.Body.String()
		if rr.Code != http.StatusOK {
			t.Fatalf("%s list = %d %s", c.name, rr.Code, body)
		}
		for _, id := range c.mine {
			if !strings.Contains(body, id) {
				t.Errorf("%s does not see its own %s: %s", c.name, id, body)
			}
		}
		for _, id := range c.others {
			if strings.Contains(body, id) {
				t.Errorf("%s sees %s of another workspace: %s", c.name, id, body)
			}
		}
	}

	// Actions: each workspace reaches only its own notifications.
	if rr := call(s, http.MethodPost, "/api/notifications/"+idA+"/acknowledge", "", b); rr.Code != http.StatusNotFound {
		t.Errorf("B acknowledges A's event = %d %s, want 404", rr.Code, rr.Body.String())
	}
	rr = call(s, http.MethodPost, "/api/notifications/bulk-actions", `{"ids":["`+idA+`"],"action":"archive"}`, b)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"ok":false,"error":"notification not found"`) {
		t.Errorf("B archives A's event in bulk = %d %s, want not found", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodPost, "/api/notifications/"+idA+"/acknowledge", "", a); rr.Code != http.StatusOK {
		t.Fatalf("A acknowledges its event = %d %s", rr.Code, rr.Body.String())
	}
	detail := call(s, http.MethodGet, "/api/notifications/"+idA, "", a).Body.String()
	if !strings.Contains(detail, `"acknowledgedAt":"`) || !strings.Contains(detail, `"step":"acknowledge"`) {
		t.Errorf("A's event after acknowledge: %s", detail)
	}
	detail = call(s, http.MethodGet, "/api/notifications/"+idB, "", b).Body.String()
	if strings.Contains(detail, `"acknowledgedAt":"`) || strings.Contains(detail, `"step":"acknowledge"`) {
		t.Errorf("B's event changed when A acted: %s", detail)
	}
	// Opening an event of a workspace gives the deployment's learning no signal.
	if rr := call(s, http.MethodPatch, "/api/notifications/"+idB, `{"read":true}`, b); rr.Code != http.StatusOK {
		t.Fatalf("B reads its event = %d %s", rr.Code, rr.Body.String())
	}
	if s.feedbackStore != nil {
		got, err := s.feedbackStore.List(ctx, feedback.Filter{EventID: idB, Limit: 10})
		if err != nil || len(got) != 0 {
			t.Errorf("feedback of a hosted event = %v, %v; want none", got, err)
		}
	} else {
		t.Fatal("the test server has no feedback store")
	}
	// A critical notification stays critical, whoever asks.
	if rr := call(s, http.MethodPatch, "/api/notifications/"+idA, `{"priority":"low"}`, a); rr.Code != http.StatusBadRequest {
		t.Errorf("lower A's critical event = %d %s, want 400", rr.Code, rr.Body.String())
	}
}

func TestHostedWorkspacesGetTheirOwnAlerts(t *testing.T) {
	hostedPipelineIsolation(t, hostedServer(t))
}
