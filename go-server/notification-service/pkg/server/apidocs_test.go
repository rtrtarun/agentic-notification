package server

import (
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/apidocs"
	"github.com/agentpulse/notification-service/pkg/config"
)

// muxNotFound is the body http.ServeMux writes when no route matches.
const muxNotFound = "404 page not found\n"

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

func docsServer(t *testing.T, enabled bool) *Server {
	t.Helper()
	return newAuthServer(t, func(c *config.Config) { c.APIDocsEnabled = enabled })
}

func specPaths(t *testing.T) map[string]map[string]any {
	t.Helper()
	raw, err := apidocs.SpecJSON()
	if err != nil {
		t.Fatalf("SpecJSON: %v", err)
	}
	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode spec: %v", err)
	}
	return doc.Paths
}

func TestAPIDocsAreOffByDefault(t *testing.T) {
	s := docsServer(t, false)
	for _, path := range []string{apidocs.DocsPath, apidocs.SpecPath, "/docs/init.js"} {
		if rr := call(s, http.MethodGet, path, "", nil); rr.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404 when API_DOCS_ENABLED is off", path, rr.Code)
		}
	}
}

func TestAPIDocsNeedNoKeyAndSendNoCORS(t *testing.T) {
	s := docsServer(t, true)
	for _, path := range []string{apidocs.DocsPath, apidocs.SpecPath, "/docs/swagger-ui.css"} {
		rr := call(s, http.MethodGet, path, "", func(r *http.Request) { r.Header.Set("Origin", "http://console.test") })
		if rr.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200 with no key", path, rr.Code)
		}
		if rr.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: sends CORS headers", path)
		}
	}
	if got := routeLabel("/docs/swagger-ui-bundle.js"); got != apidocs.DocsPath {
		t.Errorf("asset label = %q, want %q", got, apidocs.DocsPath)
	}
	if got := routeLabel(apidocs.SpecPath); got != apidocs.SpecPath {
		t.Errorf("spec label = %q", got)
	}
}

// Every path in openapi.yaml must reach a real route, so the reference never documents a
// route that does not exist.
func TestEveryDocumentedPathIsRouted(t *testing.T) {
	s := docsServer(t, true)
	methods := map[string]string{"get": http.MethodGet, "post": http.MethodPost, "put": http.MethodPut, "patch": http.MethodPatch, "delete": http.MethodDelete}
	for template, item := range specPaths(t) {
		path := pathParam.ReplaceAllString(template, "x")
		if label := routeLabel(path); label == "other" {
			t.Errorf("%s: metric label is other; add it to knownRoutes", template)
		}
		for name := range item {
			method, ok := methods[name]
			if !ok {
				continue
			}
			rr := call(s, method, path, "", nil)
			if rr.Code == http.StatusNotFound && rr.Body.String() == muxNotFound {
				t.Errorf("%s %s: no route serves it", method, template)
			}
		}
	}
}

// Every route the service labels must appear in openapi.yaml, so a new route cannot ship
// without its reference entry.
func TestEveryRouteIsDocumented(t *testing.T) {
	paths := specPaths(t)
	labels := []string{actionsRouteLabel}
	for label := range knownRoutes {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	for _, label := range labels {
		if label == apidocs.DocsPath || label == apidocs.SpecPath {
			continue
		}
		found := false
		for p := range paths {
			if p == label || strings.HasPrefix(p, label+"/") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("route %s is not in pkg/apidocs/openapi.yaml", label)
		}
	}
}
