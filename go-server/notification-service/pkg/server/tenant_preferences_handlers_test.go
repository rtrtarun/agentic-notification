package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/preferences"
)

const prefsPath = "/v1/tenants/tenant_dev/users/u1/preferences"

const fullPrefs = `{"quietHours":{"start":"22:00","end":"07:00","timezone":"Asia/Kolkata"},"mutedEventTypes":["task.*","comment.added"]}`

func decodePrefs(t *testing.T, body []byte) tenantPreferencesBody {
	t.Helper()
	var out tenantPreferencesBody
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return out
}

func TestTenantPreferencesPutGetDelete(t *testing.T) {
	s := newAuthServer(t, nil)
	if rr := call(s, http.MethodGet, prefsPath, "", withBearer); rr.Code != http.StatusNotFound || strings.TrimSpace(rr.Body.String()) != `{"error":"preferences not found"}` {
		t.Fatalf("get before any put = %d %s", rr.Code, rr.Body.String())
	}

	rr := call(s, http.MethodPut, prefsPath, fullPrefs, withBearer)
	if rr.Code != http.StatusOK {
		t.Fatalf("put = %d %s", rr.Code, rr.Body.String())
	}
	if got := strings.TrimSpace(rr.Body.String()); got != fullPrefs {
		t.Fatalf("put answered %s, want the stored object %s", got, fullPrefs)
	}
	if rr := call(s, http.MethodPut, prefsPath, fullPrefs, withKey); rr.Code != http.StatusOK {
		t.Fatalf("a repeated identical PUT = %d", rr.Code)
	}
	if rr := call(s, http.MethodGet, prefsPath, "", withKey); rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != fullPrefs {
		t.Fatalf("get = %d %s", rr.Code, rr.Body.String())
	}

	// PUT replaces: null and missing clear; the answer shows null and [].
	rr = call(s, http.MethodPut, prefsPath, `{"quietHours":null,"mutedEventTypes":["task.assigned"]}`, withBearer)
	if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != `{"quietHours":null,"mutedEventTypes":["task.assigned"]}` {
		t.Fatalf("replace = %d %s", rr.Code, rr.Body.String())
	}
	rr = call(s, http.MethodPut, prefsPath, `{"quietHours":{"start":"13:00","end":"15:00","timezone":"UTC"}}`, withBearer)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"mutedEventTypes":[]`) {
		t.Fatalf("missing mutes must answer [] = %d %s", rr.Code, rr.Body.String())
	}
	if got := decodePrefs(t, call(s, http.MethodGet, prefsPath, "", withBearer).Body.Bytes()); got.QuietHours == nil || got.QuietHours.Start != "13:00" || len(got.MutedEventTypes) != 0 {
		t.Fatalf("get after replace = %+v", got)
	}

	// Nothing set deletes and answers 200 with the empty object.
	for _, empty := range []string{`{}`, `{"quietHours":null,"mutedEventTypes":null}`, `{"mutedEventTypes":[]}`, `null`} {
		call(s, http.MethodPut, prefsPath, fullPrefs, withBearer)
		rr := call(s, http.MethodPut, prefsPath, empty, withBearer)
		if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != `{"quietHours":null,"mutedEventTypes":[]}` {
			t.Fatalf("PUT %s = %d %s", empty, rr.Code, rr.Body.String())
		}
		if rr := call(s, http.MethodGet, prefsPath, "", withBearer); rr.Code != http.StatusNotFound {
			t.Fatalf("after PUT %s, get = %d", empty, rr.Code)
		}
	}

	call(s, http.MethodPut, prefsPath, fullPrefs, withBearer)
	if rr := call(s, http.MethodDelete, prefsPath, "", withBearer); rr.Code != http.StatusNoContent || rr.Body.Len() != 0 {
		t.Fatalf("delete = %d %q", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodGet, prefsPath, "", withBearer); rr.Code != http.StatusNotFound {
		t.Fatalf("get after delete = %d", rr.Code)
	}
	if rr := call(s, http.MethodDelete, prefsPath, "", withKey); rr.Code != http.StatusNoContent {
		t.Fatalf("deleting again = %d, want 204", rr.Code)
	}
}

func TestTenantPreferencesRefusalsNameTheFieldAndSaveNothing(t *testing.T) {
	s := newAuthServer(t, nil)
	cases := map[string]string{
		`{"quietHours":{"start":"7:00","end":"08:00","timezone":"UTC"}}`:        "quietHours.start",
		`{"quietHours":{"start":"22:00","end":"22:00","timezone":"UTC"}}`:       "quietHours.end",
		`{"quietHours":{"start":"22:00","end":"07:00"}}`:                        "quietHours.timezone",
		`{"quietHours":{"start":"22:00","end":"07:00","timezone":"Local"}}`:     "quietHours.timezone",
		`{"quietHours":{"start":"22:00","end":"07:00","timezone":"Mars/Base"}}`: "quietHours.timezone",
		`{"quietHours":{}}`:                       "quietHours.start",
		`{"mutedEventTypes":["task.*","task.*"]}`: "mutedEventTypes",
		`{"mutedEventTypes":["task.["]}`:          "mutedEventTypes",
		`{"mutedEventTypes":[""]}`:                "mutedEventTypes",
		`{"mutedEventTypes":["a\u0007"]}`:         "mutedEventTypes",
		`{"mutedEventTypes":["ok"],"quietHours":{"start":"x","end":"y","timezone":"UTC"}}`: "quietHours.start",
		`{"mutedSources":["github"]}`: "mutedSources",
		`{"quietHours":{"start":"22:00","end":"07:00","timezone":"UTC","enabled":true}}`: "enabled",
		`{"updatedAt":"2026-12-05T00:00:00Z"}`:                                           "updatedAt",
	}
	for body, field := range cases {
		rr := call(s, http.MethodPut, prefsPath, body, withBearer)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), field) {
			t.Errorf("%s = %d %s, want 400 naming %s", body, rr.Code, rr.Body.String(), field)
		}
	}
	if rr := call(s, http.MethodGet, prefsPath, "", withBearer); rr.Code != http.StatusNotFound {
		t.Fatalf("a refused PUT must save nothing, get = %d", rr.Code)
	}
	for _, bad := range []string{`not json`, ``, `[]`, `{"mutedEventTypes":"task.*"}`} {
		if rr := call(s, http.MethodPut, prefsPath, bad, withBearer); rr.Code != http.StatusBadRequest {
			t.Errorf("body %q = %d, want 400", bad, rr.Code)
		}
	}
	// The refused value is never echoed.
	rr := call(s, http.MethodPut, prefsPath, `{"mutedEventTypes":["secret.[value"]}`, withBearer)
	if strings.Contains(rr.Body.String(), "secret") {
		t.Fatalf("a refused value was echoed: %s", rr.Body.String())
	}
}

func TestTenantPreferencesRefuseTenantDefaultOnEveryVerb(t *testing.T) {
	s := newAuthServer(t, nil)
	for _, tenantID := range []string{"default", "Default", "DEFAULT", "dEfAuLt", "bad%20tenant"} {
		for _, method := range []string{http.MethodPut, http.MethodGet, http.MethodDelete} {
			rr := call(s, method, "/v1/tenants/"+tenantID+"/users/u1/preferences", `{"mutedEventTypes":["x"]}`, withBearer)
			if rr.Code != http.StatusBadRequest {
				t.Errorf("%s tenant %q = %d %s, want 400", method, tenantID, rr.Code, rr.Body.String())
			}
		}
	}
	for _, method := range []string{http.MethodPut, http.MethodGet, http.MethodDelete} {
		if rr := call(s, method, "/v1/tenants/t1/users/a%20b/preferences", `{}`, withBearer); rr.Code != http.StatusBadRequest {
			t.Errorf("%s bad user id = %d", method, rr.Code)
		}
	}
}

func TestTenantPreferencesAuthentication(t *testing.T) {
	s := newAuthServer(t, nil)
	for name, edit := range map[string]func(*http.Request){"bearer": withBearer, "x-api-key": withKey} {
		if rr := call(s, http.MethodGet, prefsPath, "", edit); rr.Code != http.StatusNotFound {
			t.Errorf("%s: authenticated GET = %d, want 404 (none yet)", name, rr.Code)
		}
	}
	admin := signIn(t, s, adminEmail, adminPass)
	unauthenticated := map[string]func(*http.Request){
		"no key":       nil,
		"wrong bearer": func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") },
		"basic scheme": func(r *http.Request) { r.Header.Set("Authorization", "Basic "+testAPIKey) },
		"session":      admin.apply(true),
	}
	for name, edit := range unauthenticated {
		for _, method := range []string{http.MethodPut, http.MethodGet, http.MethodDelete} {
			if rr := call(s, method, prefsPath, fullPrefs, edit); rr.Code != http.StatusUnauthorized {
				t.Errorf("%s %s = %d, want 401", name, method, rr.Code)
			}
		}
	}
	if rr := call(s, http.MethodGet, prefsPath, "", withKey); rr.Code != http.StatusNotFound {
		t.Fatalf("an unauthenticated PUT must save nothing, get = %d", rr.Code)
	}
}

func TestTenantPreferencesMethodsRoutesAndSize(t *testing.T) {
	s := newAuthServer(t, func(c *config.Config) { c.MaxBodyBytes = 64 })
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		if rr := call(s, method, prefsPath, `{}`, withBearer); rr.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 405", method, rr.Code)
		}
	}
	for _, path := range []string{"/v1/tenants/t1/users/u1/preferences/x", "/v1/tenants/t1/users/u1/preference", "/v1/tenants/t1/other/u1/preferences"} {
		if rr := call(s, http.MethodGet, path, "", withBearer); rr.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rr.Code)
		}
	}
	big := `{"mutedEventTypes":["` + strings.Repeat("a", 100) + `"]}`
	if rr := call(s, http.MethodPut, prefsPath, big, withBearer); rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized PUT = %d, want 413", rr.Code)
	}
	if got := routeLabel(prefsPath); got != "/v1/tenants" {
		t.Errorf("routeLabel(%q) = %q, want /v1/tenants", prefsPath, got)
	}
	// The contact route is still served after routing by the last segment.
	if rr := call(s, http.MethodGet, contactPath, "", withBearer); rr.Code != http.StatusNotFound || !strings.Contains(rr.Body.String(), "contact not found") {
		t.Errorf("contact GET = %d %s", rr.Code, rr.Body.String())
	}
}

// failingTenantPrefsStore fails every call, to prove store failures answer 500.
type failingTenantPrefsStore struct{}

var errPrefsStoreDown = errors.New("store down")

func (failingTenantPrefsStore) Put(context.Context, string, string, preferences.TenantPreferences) error {
	return errPrefsStoreDown
}

func (failingTenantPrefsStore) Get(context.Context, string, string) (preferences.TenantPreferences, error) {
	return preferences.TenantPreferences{}, errPrefsStoreDown
}

func (failingTenantPrefsStore) Delete(context.Context, string, string) error {
	return errPrefsStoreDown
}

func TestTenantPreferencesStoreFailureIs500AndLogsNoPersonalData(t *testing.T) {
	var logs strings.Builder
	s := newAuthServer(t, nil)
	s.logger = captureLogger(&logs)
	s.tenantPreferences = preferences.NewTenantService(failingTenantPrefsStore{})
	for _, method := range []string{http.MethodPut, http.MethodGet, http.MethodDelete} {
		rr := call(s, method, "/v1/tenants/acme-co/users/person.secret/preferences", fullPrefs, withBearer)
		if rr.Code != http.StatusInternalServerError || strings.Contains(rr.Body.String(), "store down") {
			t.Errorf("%s = %d %s, want 500 without the cause", method, rr.Code, rr.Body.String())
		}
	}
	// A refused PUT is not logged with its values either.
	call(s, http.MethodPut, "/v1/tenants/acme-co/users/person.secret/preferences", `{"mutedEventTypes":["hidden.[x"]}`, withBearer)
	// Every line is checked, the access log included: it logs /v1/ paths as their template.
	out := logs.String()
	if !strings.Contains(out, "tenant preferences request failed") {
		t.Fatalf("the store failure must be logged:\n%s", out)
	}
	for _, private := range []string{"person.secret", "Asia/Kolkata", "task.*", "comment.added", "hidden"} {
		if strings.Contains(out, private) {
			t.Fatalf("%q reached the logs:\n%s", private, out)
		}
	}
}

func TestTenantAndWorkspacePreferencesAreIndependent(t *testing.T) {
	s := newAuthServer(t, nil)
	before := call(s, http.MethodGet, "/api/preferences", "", withKey)
	if before.Code != http.StatusOK {
		t.Fatalf("workspace get = %d", before.Code)
	}
	if rr := call(s, http.MethodPut, prefsPath, fullPrefs, withBearer); rr.Code != http.StatusOK {
		t.Fatalf("tenant put = %d", rr.Code)
	}
	after := call(s, http.MethodGet, "/api/preferences", "", withKey)
	if after.Body.String() != before.Body.String() {
		t.Fatalf("tenant preferences changed the workspace's:\n%s\n%s", before.Body.String(), after.Body.String())
	}

	ws := `{"quietHours":{"enabled":true,"start":"09:00","end":"17:00","timezone":"UTC"},"mutedSources":["taskify"]}`
	if rr := call(s, http.MethodPut, "/api/preferences", ws, withKey); rr.Code != http.StatusOK {
		t.Fatalf("workspace put = %d %s", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodGet, prefsPath, "", withBearer); strings.TrimSpace(rr.Body.String()) != fullPrefs {
		t.Fatalf("workspace preferences changed the tenant's: %s", rr.Body.String())
	}
	if rr := call(s, http.MethodGet, "/v1/tenants/tenant_dev/users/u2/preferences", "", withBearer); rr.Code != http.StatusNotFound {
		t.Fatalf("a person with nothing stored must not fall back to the workspace: %d %s", rr.Code, rr.Body.String())
	}
}

func TestTenantPreferencesOfTwoTenantsAreIndependent(t *testing.T) {
	s := newAuthServer(t, nil)
	call(s, http.MethodPut, "/v1/tenants/t1/users/u1/preferences", `{"mutedEventTypes":["one"]}`, withBearer)
	call(s, http.MethodPut, "/v1/tenants/t2/users/u1/preferences", `{"mutedEventTypes":["two"]}`, withBearer)
	one := call(s, http.MethodGet, "/v1/tenants/t1/users/u1/preferences", "", withBearer).Body.String()
	two := call(s, http.MethodGet, "/v1/tenants/t2/users/u1/preferences", "", withBearer).Body.String()
	if !strings.Contains(one, `"one"`) || strings.Contains(one, `"two"`) || !strings.Contains(two, `"two"`) {
		t.Fatalf("tenants leaked: %s | %s", one, two)
	}
	call(s, http.MethodDelete, "/v1/tenants/t2/users/u1/preferences", "", withBearer)
	if rr := call(s, http.MethodGet, "/v1/tenants/t1/users/u1/preferences", "", withBearer); rr.Code != http.StatusOK {
		t.Fatalf("deleting t2's must keep t1's: %d", rr.Code)
	}
}

// Regression: the access log wrote the raw /v1/ path, so tenant and user ids (a user id
// can be an email address) reached the logs on every /v1/tenants route since 40a-1.
func TestAccessLogNeverWritesV1Ids(t *testing.T) {
	var logs strings.Builder
	s := newAuthServer(t, nil)
	s.logger = captureLogger(&logs)
	for _, path := range []string{
		"/v1/tenants/acme-co/users/person@example.com/contact",
		"/v1/tenants/acme-co/users/person@example.com/preferences",
		"/v1/rules/rule-secret-id",
	} {
		call(s, http.MethodGet, path, "", withBearer)
	}
	out := logs.String()
	if !strings.Contains(out, `msg="request completed"`) || !strings.Contains(out, "path=/v1/tenants") || !strings.Contains(out, "path=/v1/rules") {
		t.Fatalf("access log lines missing or not templated:\n%s", out)
	}
	for _, private := range []string{"acme-co", "person@example.com", "rule-secret-id"} {
		if strings.Contains(out, private) {
			t.Fatalf("%q reached the access log:\n%s", private, out)
		}
	}
}

func TestLogPathKeepsConsolePathsAndTemplatesV1(t *testing.T) {
	for in, want := range map[string]string{
		"/api/rules/abc":                "/api/rules/abc",
		"/health":                       "/health",
		"/v1/tenants/t/users/u/contact": "/v1/tenants",
		"/v1/unknown/x":                 "other",
	} {
		if got := logPath(in); got != want {
			t.Errorf("logPath(%q) = %q, want %q", in, got, want)
		}
	}
}
