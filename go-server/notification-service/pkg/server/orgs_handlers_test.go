package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
)

func hostedServer(t *testing.T) *Server {
	t.Helper()
	return newAuthServer(t, func(c *config.Config) { c.HostedMode = true })
}

// newWorkspace makes an organisation and a key through the operator routes, and returns both ids and the key.
func newWorkspace(t *testing.T, s *Server, name string) (orgID, keyID, key string) {
	t.Helper()
	rr := call(s, http.MethodPost, orgsPrefix, `{"name":"`+name+`"}`, withKey)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create organisation = %d %s", rr.Code, rr.Body.String())
	}
	var org struct{ ID string }
	_ = json.Unmarshal(rr.Body.Bytes(), &org)
	rr = call(s, http.MethodPost, orgsPrefix+"/"+org.ID+"/keys", `{"name":"ci"}`, withKey)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create key = %d %s", rr.Code, rr.Body.String())
	}
	var k struct{ ID, Prefix, Key string }
	_ = json.Unmarshal(rr.Body.Bytes(), &k)
	if !strings.HasPrefix(k.Key, k.Prefix+"_") {
		t.Fatalf("key %q does not start with %q", k.Key, k.Prefix)
	}
	return org.ID, k.ID, k.Key
}

func withWorkspaceKey(key string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("X-API-Key", key) }
}

func TestOrganisationsNeedHostedMode(t *testing.T) {
	s := newAuthServer(t, nil)
	rr := call(s, http.MethodPost, orgsPrefix, `{"name":"Acme"}`, withKey)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "hosted mode is off") {
		t.Fatalf("create with hosted mode off = %d %s", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodGet, orgsPrefix, "", withKey); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"orgs":[]`) {
		t.Fatalf("list = %d %s", rr.Code, rr.Body.String())
	}
}

func TestOnlyAnOperatorManagesOrganisations(t *testing.T) {
	s := hostedServer(t)
	orgID, _, key := newWorkspace(t, s, "Acme")
	member := addMember(t, s, "member@corp.com")
	admin := signIn(t, s, adminEmail, adminPass)

	if rr := call(s, http.MethodGet, orgsPrefix, "", member.apply(false)); rr.Code != http.StatusForbidden {
		t.Errorf("member list = %d, want 403", rr.Code)
	}
	if rr := call(s, http.MethodPost, orgsPrefix, `{"name":"x"}`, member.apply(true)); rr.Code != http.StatusForbidden {
		t.Errorf("member create = %d, want 403", rr.Code)
	}
	// A workspace key never manages organisations, not even its own.
	if rr := call(s, http.MethodGet, orgsPrefix+"/"+orgID+"/keys", "", withWorkspaceKey(key)); rr.Code != http.StatusForbidden {
		t.Errorf("workspace key list keys = %d, want 403", rr.Code)
	}
	// An admin of the deployment's own workspace is an operator; a session write needs CSRF.
	if rr := call(s, http.MethodPost, orgsPrefix, `{"name":"Beta"}`, admin.apply(false)); rr.Code != http.StatusForbidden {
		t.Errorf("admin create without CSRF = %d, want 403", rr.Code)
	}
	if rr := call(s, http.MethodPost, orgsPrefix, `{"name":"Beta"}`, admin.apply(true)); rr.Code != http.StatusCreated {
		t.Errorf("admin create = %d %s", rr.Code, rr.Body.String())
	}
	rr := call(s, http.MethodGet, orgsPrefix, "", admin.apply(false))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Acme") || !strings.Contains(rr.Body.String(), "Beta") {
		t.Errorf("admin list = %d %s", rr.Code, rr.Body.String())
	}
}

func TestOrganisationRoutes(t *testing.T) {
	s := hostedServer(t)
	orgID, keyID, key := newWorkspace(t, s, "Acme")

	if rr := call(s, http.MethodGet, orgsPrefix+"/"+orgID, "", withKey); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"status":"active"`) {
		t.Fatalf("get = %d %s", rr.Code, rr.Body.String())
	}
	rr := call(s, http.MethodGet, orgsPrefix+"/"+orgID+"/keys", "", withKey)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), keyID) {
		t.Fatalf("list keys = %d %s", rr.Code, rr.Body.String())
	}
	// The list never holds the key or its hash.
	if body := rr.Body.String(); strings.Contains(body, key) || strings.Contains(body, "hash") || strings.Contains(body, "tenant") {
		t.Fatalf("the key list shows a secret or a tenant id: %s", body)
	}
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, orgsPrefix, `{"name":""}`, http.StatusBadRequest},
		{http.MethodPost, orgsPrefix, `not json`, http.StatusBadRequest},
		{http.MethodPatch, orgsPrefix + "/" + orgID, `{"status":"deleted"}`, http.StatusBadRequest},
		{http.MethodPatch, orgsPrefix + "/org_unknown", `{"name":"x"}`, http.StatusNotFound},
		{http.MethodGet, orgsPrefix + "/org_unknown", "", http.StatusNotFound},
		{http.MethodGet, orgsPrefix + "/org_unknown/keys", "", http.StatusNotFound},
		{http.MethodPost, orgsPrefix + "/org_unknown/keys", `{"name":"x"}`, http.StatusNotFound},
		{http.MethodDelete, orgsPrefix + "/org_unknown/keys/" + keyID, "", http.StatusNotFound},
		{http.MethodGet, orgsPrefix + "/" + orgID + "/other", "", http.StatusNotFound},
		{http.MethodPut, orgsPrefix, "", http.StatusMethodNotAllowed},
		{http.MethodDelete, orgsPrefix + "/" + orgID, "", http.StatusMethodNotAllowed},
		{http.MethodGet, orgsPrefix + "/" + orgID + "/keys/" + keyID, "", http.StatusMethodNotAllowed},
	} {
		if rr := call(s, tc.method, tc.path, tc.body, withKey); rr.Code != tc.want {
			t.Errorf("%s %s = %d %s, want %d", tc.method, tc.path, rr.Code, rr.Body.String(), tc.want)
		}
	}
}

func TestWorkspaceKeyReadsItsWorkspace(t *testing.T) {
	s := hostedServer(t)
	orgA, _, keyA := newWorkspace(t, s, "Acme")
	orgB, _, keyB := newWorkspace(t, s, "Beta")
	for _, tc := range []struct{ key, org, name string }{{keyA, orgA, "Acme"}, {keyB, orgB, "Beta"}} {
		rr := call(s, http.MethodGet, workspacePath, "", withWorkspaceKey(tc.key))
		var got workspaceView
		_ = json.Unmarshal(rr.Body.Bytes(), &got)
		if rr.Code != http.StatusOK || got != (workspaceView{OrgID: tc.org, Name: tc.name, Hosted: true}) {
			t.Errorf("workspace = %d %s", rr.Code, rr.Body.String())
		}
	}
	rr := call(s, http.MethodGet, workspacePath, "", withKey)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"orgId":"default"`) || !strings.Contains(rr.Body.String(), `"hosted":false`) {
		t.Errorf("deployment workspace = %d %s", rr.Code, rr.Body.String())
	}
}

func TestRevokedAndSuspendedKeysStopAtOnce(t *testing.T) {
	s := hostedServer(t)
	orgID, keyID, key := newWorkspace(t, s, "Acme")
	if rr := call(s, http.MethodPatch, orgsPrefix+"/"+orgID, `{"status":"suspended"}`, withKey); rr.Code != http.StatusOK {
		t.Fatalf("suspend = %d %s", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodGet, workspacePath, "", withWorkspaceKey(key)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("key of a suspended organisation = %d, want 401", rr.Code)
	}
	if rr := call(s, http.MethodPatch, orgsPrefix+"/"+orgID, `{"status":"active"}`, withKey); rr.Code != http.StatusOK {
		t.Fatalf("activate = %d", rr.Code)
	}
	if rr := call(s, http.MethodGet, workspacePath, "", withWorkspaceKey(key)); rr.Code != http.StatusOK {
		t.Fatalf("key after activation = %d", rr.Code)
	}
	if rr := call(s, http.MethodDelete, orgsPrefix+"/"+orgID+"/keys/"+keyID, "", withKey); rr.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d %s", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodGet, workspacePath, "", withWorkspaceKey(key)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("revoked key = %d, want 401", rr.Code)
	}
	// An unknown key of the right form is refused like a wrong service key.
	if rr := call(s, http.MethodGet, workspacePath, "", withWorkspaceKey("ak_aaaaaaaa_unknown")); rr.Code != http.StatusUnauthorized || !strings.Contains(rr.Body.String(), errBadAPIKey) {
		t.Fatalf("unknown key = %d %s", rr.Code, rr.Body.String())
	}
}

// publicPaths answer without the auth middleware, so a workspace key there is not used.
var publicPaths = map[string]bool{
	"/health": true, "/healthz": true, "/webhooks/github": true, "/v1/actions/{token}": true,
}

// TestAWorkspaceKeyReachesOnlyItsAllowedRoutes is the isolation guard of the MVP path: every
// documented route that a workspace key could reach answers 403, apart from the reads that workspaceRoute allows.
// A new route is thus closed to hosted workspaces until its handler reads the principal's tenant.
func TestAWorkspaceKeyReachesOnlyItsAllowedRoutes(t *testing.T) {
	s := hostedServer(t)
	_, _, key := newWorkspace(t, s, "Acme")
	methods := map[string]string{"get": http.MethodGet, "post": http.MethodPost, "put": http.MethodPut, "patch": http.MethodPatch, "delete": http.MethodDelete}
	checked := 0
	for template, item := range specPaths(t) {
		if publicPaths[template] || strings.HasPrefix(template, authPrefix+"/") && template != authPrefix+"/me" && template != authPrefix+"/logout" && template != authPrefix+"/password" {
			continue
		}
		path := pathParam.ReplaceAllString(template, "x")
		for name := range item {
			method, ok := methods[name]
			if !ok {
				continue
			}
			rr := call(s, method, path, `{}`, withWorkspaceKey(key))
			if workspaceRoute(method, path) {
				if rr.Code == http.StatusForbidden {
					t.Errorf("%s %s: an allowed route answered 403", method, template)
				}
				continue
			}
			checked++
			if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), errNotForWorkspaces) {
				t.Errorf("%s %s = %d %s, want 403 %q", method, template, rr.Code, rr.Body.String(), errNotForWorkspaces)
			}
		}
	}
	if checked < 50 {
		t.Fatalf("checked only %d routes; the spec walk is probably broken", checked)
	}
	// The stream is not in the spec walk's methods with a body; check it on its own.
	if rr := call(s, http.MethodGet, "/api/stream", "", withWorkspaceKey(key)); rr.Code != http.StatusForbidden {
		t.Errorf("stream = %d, want 403", rr.Code)
	}
}

func TestWorkspaceKeysWorkWithoutTheServiceKeyAndNeverBecomeIt(t *testing.T) {
	s := newAuthServer(t, func(c *config.Config) { c.HostedMode = true })
	_, _, key := newWorkspace(t, s, "Acme")
	s.cfg.APIKey = ""
	if rr := call(s, http.MethodGet, workspacePath, "", withWorkspaceKey(key)); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"hosted":true`) {
		t.Fatalf("workspace key with no service key = %d %s", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodGet, "/api/deliveries", "", withWorkspaceKey(key)); rr.Code != http.StatusForbidden {
		t.Fatalf("deliveries with a workspace key and no service key = %d, want 403", rr.Code)
	}
}

func TestEachWorkspaceHasItsOwnRateLimitBucket(t *testing.T) {
	s := hostedServer(t)
	a := withPrincipal(workspaceTestRequest(), principal{workspace: &workspacePrincipal{orgID: "org_a", tenantID: "~a", keyID: "key_a"}})
	b := withPrincipal(workspaceTestRequest(), principal{workspace: &workspacePrincipal{orgID: "org_b", tenantID: "~b", keyID: "key_b"}})
	service := withPrincipal(workspaceTestRequest(), principal{service: true})
	ka, _ := s.caller(groupNotify, a)
	kb, _ := s.caller(groupNotify, b)
	ks, _ := s.caller(groupNotify, service)
	if ka == kb || ka == ks || kb == ks {
		t.Fatalf("buckets are shared: %q %q %q", ka, kb, ks)
	}
}

func TestAWorkspacePrincipalIsNeverAnAdminOfTheDeployment(t *testing.T) {
	p := principal{workspace: &workspacePrincipal{orgID: "org_a", tenantID: "~a", keyID: "key_a"}}
	if p.admin() || p.operator() || p.service {
		t.Fatal("a workspace principal has deployment rights")
	}
	if p.tenantID() != "~a" || (principal{service: true}).tenantID() != "default" {
		t.Fatal("tenantID is wrong")
	}
	if !strings.HasPrefix(p.actor(), apiKeyLabel+":") {
		t.Fatalf("actor = %q", p.actor())
	}
}

func workspaceTestRequest() *http.Request {
	r, _ := http.NewRequest(http.MethodGet, "/notify", nil)
	return r
}
