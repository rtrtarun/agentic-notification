package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The three default rules Taskify registers for a workspace, as its client sends them
// (taskify internal/service DefaultRules).
var taskifyDefaultRules = []string{
	`{"tenantId":"tenant_dev","name":"taskify:ws-1:critical-or-blocked","attentionClass":"critical","matchAny":[{"payloadMatch":{"priority":"p1_critical","workspaceId":"ws-1"}},{"payloadMatch":{"blockedReason":"manual","status":"blocked","workspaceId":"ws-1"}},{"eventTypes":["task.escalated"],"payloadMatch":{"workspaceId":"ws-1"}}],"channels":["slack","email","in_app"],"bypassDigest":true}`,
	`{"tenantId":"tenant_dev","name":"taskify:ws-1:assignments-and-mentions","matchAny":[{"eventTypes":["task.assigned"],"payloadMatch":{"workspaceId":"ws-1"}},{"eventTypes":["task.comment_added"],"payloadMatch":{"isMentioned":true,"workspaceId":"ws-1"}}],"channels":["in_app","email"]}`,
	`{"tenantId":"tenant_dev","name":"taskify:ws-1:low-priority-digest","matchAny":[{"payloadMatch":{"priority":"p4_low","workspaceId":"ws-1"}}],"channels":["digest"]}`,
}

func createdID(t *testing.T, body string) string {
	t.Helper()
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.ID == "" {
		t.Fatalf("no id in %s", body)
	}
	return out.ID
}

func TestTaskifyDefaultRulesAreAcceptedListedAndRepeatable(t *testing.T) {
	s := newAuthServer(t, nil)
	var ids []string
	for _, body := range taskifyDefaultRules {
		rr := call(s, http.MethodPost, "/v1/rules", body, withBearer)
		if rr.Code != http.StatusCreated {
			t.Fatalf("create = %d %s", rr.Code, rr.Body.String())
		}
		ids = append(ids, createdID(t, rr.Body.String()))
	}
	for i, body := range taskifyDefaultRules {
		rr := call(s, http.MethodPost, "/v1/rules", body, withBearer)
		if rr.Code != http.StatusCreated || createdID(t, rr.Body.String()) != ids[i] {
			t.Fatalf("repeat %d = %d %s, want id %s", i, rr.Code, rr.Body.String(), ids[i])
		}
	}
	rr := call(s, http.MethodGet, "/v1/rules?tenantId=tenant_dev", "", withBearer)
	var out struct {
		Rules []struct {
			ID, TenantID, Name, AttentionClass string
		} `json:"rules"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || len(out.Rules) != 3 {
		t.Fatalf("list = %d %s", rr.Code, rr.Body.String())
	}
	for i, r := range out.Rules {
		if r.ID != ids[i] || r.TenantID != "tenant_dev" {
			t.Fatalf("rule %d = %+v", i, r)
		}
	}
}

func TestTenantRulesStayOutOfTheConsole(t *testing.T) {
	s := newAuthServer(t, nil)
	call(s, http.MethodPost, "/v1/rules", taskifyDefaultRules[0], withBearer)
	if rr := call(s, http.MethodGet, "/api/rules", "", withKey); strings.Contains(rr.Body.String(), "taskify:") {
		t.Fatalf("a tenant rule is listed by the console: %s", rr.Body.String())
	}
	// A catch-all tenant rule changes nothing for workspace events.
	call(s, http.MethodPost, "/v1/rules", `{"tenantId":"t1","name":"all","attentionClass":"background","matchAny":[{}]}`, withBearer)
	rr := call(s, http.MethodPost, "/api/rules/test", `{"source":"github","eventType":"push"}`, withKey)
	if !strings.Contains(rr.Body.String(), `"attentionClass":"standard"`) {
		t.Fatalf("workspace evaluation changed: %s", rr.Body.String())
	}
}

func TestTenantRuleRefusalsOverHTTP(t *testing.T) {
	s := newAuthServer(t, nil)
	ok := `"matchAny":[{"eventTypes":["a"]}]`
	cases := []struct {
		body string
		code int
		want string
	}{
		{`{"tenantId":"default","name":"r",` + ok + `}`, 400, "reserved"},
		{`{"name":"r",` + ok + `}`, 400, "tenantId"},
		{`{"tenantId":"t1",` + ok + `}`, 400, "name"},
		{`{"tenantId":"t1","name":"r"}`, 400, "matchAny"},
		{`{"tenantId":"t1","name":"r","attentionClass":"critical","matchAny":[{}]}`, 400, "matchAny[0]"},
		{`{"tenantId":"t1","name":"r","attentionClas":"critical",` + ok + `}`, 400, "attentionClas"},
		{`{"tenantId":"t1","name":"r","matchAny":[{"eventType":["a"]}]}`, 400, "eventType"},
		{`{"tenantId":"t1","name":"r","adaptive":true,` + ok + `}`, 400, "adaptive"},
		{`{"tenantId":"t1","name":"r","matchAny":"x"}`, 400, errInvalidPayload},
		{`not json`, 400, errInvalidPayload},
		{``, 400, errInvalidPayload},
	}
	for _, tc := range cases {
		rr := call(s, http.MethodPost, "/v1/rules", tc.body, withBearer)
		if rr.Code != tc.code || !strings.Contains(rr.Body.String(), tc.want) {
			t.Errorf("%s = %d %s, want %d mentioning %q", tc.body, rr.Code, rr.Body.String(), tc.code, tc.want)
		}
	}
	if rr := call(s, http.MethodGet, "/v1/rules?tenantId=t1", "", withBearer); !strings.Contains(rr.Body.String(), `"rules":[]`) {
		t.Fatalf("refused rules were stored, or an empty list is not []: %s", rr.Body.String())
	}
	for _, path := range []string{"/v1/rules", "/v1/rules?tenantId=default"} {
		if rr := call(s, http.MethodGet, path, "", withBearer); rr.Code != http.StatusBadRequest {
			t.Errorf("GET %s = %d, want 400", path, rr.Code)
		}
	}
}

func TestTenantRuleConflictAndTooLarge(t *testing.T) {
	s := newAuthServer(t, nil)
	call(s, http.MethodPost, "/v1/rules", `{"tenantId":"t1","name":"r","matchAny":[{}]}`, withBearer)
	rr := call(s, http.MethodPost, "/v1/rules", `{"tenantId":"t1","name":"r","matchAny":[{}],"bypassDigest":true}`, withBearer)
	if rr.Code != http.StatusConflict {
		t.Fatalf("conflict = %d %s", rr.Code, rr.Body.String())
	}
	s.cfg.MaxBodyBytes = 10
	if rr := call(s, http.MethodPost, "/v1/rules", `{"tenantId":"t1","name":"r2","matchAny":[{}]}`, withBearer); rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large = %d", rr.Code)
	}
}

func TestTenantRuleDeleteIsScopedByTenant(t *testing.T) {
	s := newAuthServer(t, nil)
	id := createdID(t, call(s, http.MethodPost, "/v1/rules", taskifyDefaultRules[2], withBearer).Body.String())
	other := call(s, http.MethodDelete, "/v1/rules/"+id+"?tenantId=tenant_2", "", withBearer)
	unknown := call(s, http.MethodDelete, "/v1/rules/tr-nope?tenantId=tenant_2", "", withBearer)
	if other.Code != http.StatusNotFound || other.Body.String() != unknown.Body.String() {
		t.Fatalf("another tenant's rule must look unknown: %d %s vs %s", other.Code, other.Body.String(), unknown.Body.String())
	}
	if rr := call(s, http.MethodDelete, "/v1/rules/"+id, "", withBearer); rr.Code != http.StatusBadRequest {
		t.Fatalf("no tenantId = %d", rr.Code)
	}
	if rr := call(s, http.MethodDelete, "/v1/rules/"+id+"?tenantId=tenant_dev", "", withBearer); rr.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rr.Code, rr.Body.String())
	}
}

func TestTenantRulesAuthRoutesAndAudit(t *testing.T) {
	s := newAuthServer(t, nil)
	if rr := call(s, http.MethodPost, "/v1/rules", taskifyDefaultRules[0], nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("no key = %d", rr.Code)
	}
	admin := signIn(t, s, adminEmail, adminPass)
	if rr := call(s, http.MethodPost, "/v1/rules", taskifyDefaultRules[0], admin.apply(true)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("a session = %d", rr.Code)
	}
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{http.MethodPut, "/v1/rules", 405},
		{http.MethodGet, "/v1/rules/tr-1", 405},
		{http.MethodDelete, "/v1/rules", 405},
		{http.MethodDelete, "/v1/rules/a/b", 404},
	} {
		if rr := call(s, tc.method, tc.path, "", withBearer); rr.Code != tc.code {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, rr.Code, tc.code)
		}
	}
	id := createdID(t, call(s, http.MethodPost, "/v1/rules", taskifyDefaultRules[2], withBearer).Body.String())
	call(s, http.MethodDelete, "/v1/rules/"+id+"?tenantId=tenant_dev", "", withBearer)
	trail := call(s, http.MethodGet, "/api/audit", "", withKey).Body.String()
	for _, want := range []string{"tenant_rule.create", "tenant_rule.delete", "tenant_dev/" + id} {
		if !strings.Contains(trail, want) {
			t.Errorf("audit trail lacks %q: %s", want, trail)
		}
	}
	if got := routeLabel("/v1/rules/" + id); got != "/v1/rules" {
		t.Errorf("route label = %q", got)
	}
}
