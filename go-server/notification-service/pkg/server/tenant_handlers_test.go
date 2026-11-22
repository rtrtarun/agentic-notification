package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func captureLogger(b *strings.Builder) *slog.Logger {
	return slog.New(slog.NewTextHandler(b, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func httptestRequest(path string) *http.Request {
	return httptest.NewRequest(http.MethodGet, path, nil)
}

const contactPath = "/v1/tenants/tenant_dev/users/u1/contact"

func withBearer(r *http.Request) { r.Header.Set("Authorization", "Bearer "+testAPIKey) }

func TestBearerAndXAPIKeyBothAuthenticate(t *testing.T) {
	s := newAuthServer(t, nil)
	for name, edit := range map[string]func(*http.Request){"bearer": withBearer, "x-api-key": withKey} {
		if rr := call(s, http.MethodGet, contactPath, "", edit); rr.Code != http.StatusNotFound {
			t.Errorf("%s: authenticated call = %d, want 404 (no contact yet)", name, rr.Code)
		}
	}
	bad := func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") }
	if rr := call(s, http.MethodGet, contactPath, "", bad); rr.Code != http.StatusUnauthorized {
		t.Errorf("wrong bearer = %d, want 401", rr.Code)
	}
	if rr := call(s, http.MethodGet, contactPath, "", nil); rr.Code != http.StatusUnauthorized {
		t.Errorf("no key = %d, want 401", rr.Code)
	}
	basic := func(r *http.Request) { r.Header.Set("Authorization", "Basic "+testAPIKey) }
	if rr := call(s, http.MethodGet, contactPath, "", basic); rr.Code != http.StatusUnauthorized {
		t.Errorf("a Basic scheme must not count as a key, got %d", rr.Code)
	}
}

func TestBearerKeyWorksOnExistingRoutesToo(t *testing.T) {
	s := newAuthServer(t, nil)
	if rr := call(s, http.MethodGet, "/events", "", withBearer); rr.Code != http.StatusOK {
		t.Fatalf("GET /events with bearer = %d %s", rr.Code, rr.Body.String())
	}
}

func TestV1RefusesASignedInSession(t *testing.T) {
	s := newAuthServer(t, nil)
	admin := signIn(t, s, adminEmail, adminPass)
	if rr := call(s, http.MethodGet, contactPath, "", admin.apply(false)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("a session on /v1 = %d, want 401", rr.Code)
	}
}

func TestHealthzAnswersLikeHealthWithoutAKey(t *testing.T) {
	s := newAuthServer(t, nil)
	a, b := call(s, http.MethodGet, "/health", "", nil), call(s, http.MethodGet, "/healthz", "", nil)
	if a.Code != http.StatusOK || b.Code != http.StatusOK || a.Body.String() != b.Body.String() {
		t.Fatalf("/health = %d %s, /healthz = %d %s", a.Code, a.Body.String(), b.Code, b.Body.String())
	}
}

func TestContactPutGetDelete(t *testing.T) {
	s := newAuthServer(t, nil)
	body := `{"email":"asha@example.com","slackUserId":"U0123ABCD","phone":"+919876543210"}`
	if rr := call(s, http.MethodPut, contactPath, body, withBearer); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"slackUserId":"U0123ABCD"`) {
		t.Fatalf("put = %d %s", rr.Code, rr.Body.String())
	}
	if rr := call(s, http.MethodPut, contactPath, body, withBearer); rr.Code != http.StatusOK {
		t.Fatalf("a repeated identical PUT = %d", rr.Code)
	}
	if rr := call(s, http.MethodGet, contactPath, "", withBearer); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "asha@example.com") {
		t.Fatalf("get = %d %s", rr.Code, rr.Body.String())
	}

	// PUT replaces: null and missing clear.
	if rr := call(s, http.MethodPut, contactPath, `{"email":"new@example.com","slackUserId":null}`, withBearer); rr.Code != http.StatusOK {
		t.Fatalf("replace = %d %s", rr.Code, rr.Body.String())
	}
	rr := call(s, http.MethodGet, contactPath, "", withBearer)
	if !strings.Contains(rr.Body.String(), `"slackUserId":null`) || !strings.Contains(rr.Body.String(), `"phone":null`) || !strings.Contains(rr.Body.String(), "new@example.com") {
		t.Fatalf("fields must be cleared: %s", rr.Body.String())
	}

	// All empty deletes.
	if rr := call(s, http.MethodPut, contactPath, `{"email":null,"slackUserId":null,"phone":null}`, withBearer); rr.Code != http.StatusOK {
		t.Fatalf("empty put = %d", rr.Code)
	}
	if rr := call(s, http.MethodGet, contactPath, "", withBearer); rr.Code != http.StatusNotFound {
		t.Fatalf("after an all-empty PUT, get = %d", rr.Code)
	}

	call(s, http.MethodPut, contactPath, body, withBearer)
	if rr := call(s, http.MethodDelete, contactPath, "", withBearer); rr.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rr.Code)
	}
	if rr := call(s, http.MethodDelete, contactPath, "", withBearer); rr.Code != http.StatusNoContent {
		t.Fatalf("deleting again = %d, want 204", rr.Code)
	}
}

func TestContactRefusalsNameTheFieldAndSaveNothing(t *testing.T) {
	s := newAuthServer(t, nil)
	cases := map[string]string{
		`{"email":"Asha <asha@example.com>"}`:    "email",
		`{"slackUserId":"u0123abcd"}`:            "slackUserId",
		`{"phone":"919876543210"}`:               "phone",
		`{"email":"ok@example.com","phone":"x"}`: "phone",
	}
	for body, field := range cases {
		rr := call(s, http.MethodPut, contactPath, body, withBearer)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), field) {
			t.Errorf("%s = %d %s, want 400 naming %s", body, rr.Code, rr.Body.String(), field)
		}
	}
	if rr := call(s, http.MethodGet, contactPath, "", withBearer); rr.Code != http.StatusNotFound {
		t.Fatalf("a refused PUT must save nothing, get = %d", rr.Code)
	}
	if rr := call(s, http.MethodPut, contactPath, `not json`, withBearer); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad json = %d", rr.Code)
	}
}

func TestV1RefusesTenantDefaultAndBadIDs(t *testing.T) {
	s := newAuthServer(t, nil)
	for _, tenantID := range []string{"default", "Default", "DEFAULT", "bad%20tenant"} {
		for _, method := range []string{http.MethodPut, http.MethodGet, http.MethodDelete} {
			rr := call(s, method, "/v1/tenants/"+tenantID+"/users/u1/contact", `{"email":"a@example.com"}`, withBearer)
			if rr.Code != http.StatusBadRequest {
				t.Errorf("%s tenant %q = %d %s, want 400", method, tenantID, rr.Code, rr.Body.String())
			}
		}
	}
	if rr := call(s, http.MethodPut, "/v1/tenants/t1/users/a%20b/contact", `{}`, withBearer); rr.Code != http.StatusBadRequest {
		t.Errorf("bad user id = %d", rr.Code)
	}
}

func TestContactsOfTwoTenantsAreIndependent(t *testing.T) {
	s := newAuthServer(t, nil)
	call(s, http.MethodPut, "/v1/tenants/t1/users/u1/contact", `{"email":"one@example.com"}`, withBearer)
	call(s, http.MethodPut, "/v1/tenants/t2/users/u1/contact", `{"email":"two@example.com"}`, withBearer)
	one := call(s, http.MethodGet, "/v1/tenants/t1/users/u1/contact", "", withBearer).Body.String()
	two := call(s, http.MethodGet, "/v1/tenants/t2/users/u1/contact", "", withBearer).Body.String()
	if !strings.Contains(one, "one@example.com") || strings.Contains(one, "two@example.com") || !strings.Contains(two, "two@example.com") {
		t.Fatalf("tenants leaked: %s | %s", one, two)
	}
}

func TestV1RoutesAndMethods(t *testing.T) {
	s := newAuthServer(t, nil)
	for _, path := range []string{"/v1/tenants/t1", "/v1/tenants/t1/users/u1", "/v1/tenants/t1/users/u1/contact/x", "/v1/tenants/t1/other/u1/contact"} {
		if rr := call(s, http.MethodGet, path, "", withBearer); rr.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rr.Code)
		}
	}
	if rr := call(s, http.MethodPost, contactPath, `{}`, withBearer); rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d, want 405", rr.Code)
	}
}

func TestContactAddressesAreNeverLogged(t *testing.T) {
	var logs strings.Builder
	s := newAuthServer(t, nil)
	s.logger = captureLogger(&logs)
	call(s, http.MethodPut, contactPath, `{"email":"secret.person@example.com","phone":"+919876543210"}`, withBearer)
	call(s, http.MethodPut, contactPath, `{"email":"bad address"}`, withBearer)
	if strings.Contains(logs.String(), "secret.person") || strings.Contains(logs.String(), "919876543210") || strings.Contains(logs.String(), "bad address") {
		t.Fatalf("a contact address reached the logs:\n%s", logs.String())
	}
}

func TestRouteLabelCollapsesV1Ids(t *testing.T) {
	cases := map[string]string{
		"/v1/tenants/acme/users/u1/contact":  "/v1/tenants",
		"/v1/tenants/other/users/u9/contact": "/v1/tenants",
		"/v1/unknown/x":                      "other",
		"/healthz":                           "/healthz",
	}
	for path, want := range cases {
		if got := routeLabel(path); got != want {
			t.Errorf("routeLabel(%q) = %q, want %q", path, got, want)
		}
	}
	if traceRoute(httptestRequest("/healthz")) != "" {
		t.Error("/healthz must not be traced, like /health")
	}
}
