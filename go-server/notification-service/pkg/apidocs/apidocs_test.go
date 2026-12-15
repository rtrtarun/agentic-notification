package apidocs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newHandler(t *testing.T) *Handler {
	t.Helper()
	h, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h
}

func get(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestSpecJSONIsAnOpenAPIDocument(t *testing.T) {
	raw, err := SpecJSON()
	if err != nil {
		t.Fatalf("SpecJSON: %v", err)
	}
	var doc struct {
		OpenAPI string                    `json:"openapi"`
		Info    struct{ Version string }  `json:"info"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.") {
		t.Errorf("openapi = %q, want 3.x", doc.OpenAPI)
	}
	if doc.Info.Version == "" {
		t.Error("info.version is empty")
	}
	for _, p := range []string{"/health", "/v1/notify", "/api/rules", "/webhooks/github", "/v1/actions/{token}"} {
		if _, ok := doc.Paths[p]; !ok {
			t.Errorf("path %s is missing", p)
		}
	}
}

// Every operation must name a tag, a summary and at least one response, and every
// $ref must point at something that exists, so the page has no broken entries.
func TestEveryOperationIsComplete(t *testing.T) {
	raw, err := SpecJSON()
	if err != nil {
		t.Fatalf("SpecJSON: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	methods := map[string]bool{"get": true, "put": true, "post": true, "delete": true, "patch": true, "head": true}
	paths := doc["paths"].(map[string]any)
	for path, item := range paths {
		for method, op := range item.(map[string]any) {
			if !methods[method] {
				continue
			}
			o := op.(map[string]any)
			if tags, _ := o["tags"].([]any); len(tags) == 0 {
				t.Errorf("%s %s has no tag", method, path)
			}
			if s, _ := o["summary"].(string); s == "" {
				t.Errorf("%s %s has no summary", method, path)
			}
			if r, _ := o["responses"].(map[string]any); len(r) == 0 {
				t.Errorf("%s %s has no response", method, path)
			}
		}
	}
	checkRefs(t, doc, doc, "")
}

func checkRefs(t *testing.T, root, v any, at string) {
	t.Helper()
	switch n := v.(type) {
	case map[string]any:
		if ref, ok := n["$ref"].(string); ok {
			if !resolves(root, ref) {
				t.Errorf("%s: $ref %s does not resolve", at, ref)
			}
		}
		for k, item := range n {
			checkRefs(t, root, item, at+"/"+k)
		}
	case []any:
		for _, item := range n {
			checkRefs(t, root, item, at)
		}
	}
}

func resolves(root any, ref string) bool {
	parts, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return false
	}
	cur := root
	for _, p := range strings.Split(parts, "/") {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		if cur, ok = m[p]; !ok {
			return false
		}
	}
	return true
}

func TestHandlerServesTheSpec(t *testing.T) {
	rec := get(t, newHandler(t), http.MethodGet, SpecPath)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	if !json.Valid(rec.Body.Bytes()) {
		t.Error("body is not JSON")
	}
}

func TestHandlerServesThePageWithAStrictPolicy(t *testing.T) {
	h := newHandler(t)
	for _, path := range []string{DocsPath, DocsPath + "/"} {
		rec := get(t, h, http.MethodGet, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", path, rec.Code)
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-eval") {
			t.Errorf("%s: CSP = %q", path, csp)
		}
		if rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: page can be framed", path)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `src="/docs/init.js"`) || strings.Contains(body, "<script>") {
			t.Errorf("%s: page must load init.js and have no inline script", path)
		}
	}
}

func TestHandlerServesOnlyKnownAssets(t *testing.T) {
	h := newHandler(t)
	for name, wantType := range assetTypes {
		rec := get(t, h, http.MethodGet, assetPrefix+name)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("%s: status = %d, %d bytes", name, rec.Code, rec.Body.Len())
		}
		if got := rec.Header().Get("Content-Type"); got != wantType {
			t.Errorf("%s: Content-Type = %q, want %q", name, got, wantType)
		}
	}
	for _, path := range []string{"/docs/SWAGGER-UI-LICENSE", "/docs/../openapi.yaml", "/docs/assets/init.js", "/docs/x.js", "/elsewhere"} {
		if rec := get(t, h, http.MethodGet, path); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
		}
	}
}

func TestHandlerRefusesOtherMethods(t *testing.T) {
	h := newHandler(t)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := get(t, h, method, SpecPath)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != allowedMethods {
			t.Errorf("%s: status = %d, Allow = %q", method, rec.Code, rec.Header().Get("Allow"))
		}
	}
	if rec := get(t, h, http.MethodHead, DocsPath); rec.Code != http.StatusOK {
		t.Errorf("HEAD: status = %d", rec.Code)
	}
}

func TestJSONValueConvertsAnyKeyedMapsAndRefusesOtherKeys(t *testing.T) {
	in := map[any]any{"a": []any{map[any]any{"b": 1}}, "c": map[string]any{"d": []any{"e"}}}
	out, err := jsonValue(in)
	if err != nil {
		t.Fatalf("jsonValue: %v", err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if got, want := string(raw), `{"a":[{"b":1}],"c":{"d":["e"]}}`; got != want {
		t.Errorf("json = %s, want %s", got, want)
	}
	for name, bad := range map[string]any{
		"top":      map[any]any{1: "x"},
		"in map":   map[any]any{"a": map[any]any{true: "x"}},
		"in slice": []any{map[any]any{2.5: "x"}},
		"in typed": map[string]any{"a": map[any]any{3: "x"}},
	} {
		if _, err := jsonValue(bad); err == nil || !strings.Contains(err.Error(), "is not a string") {
			t.Errorf("%s: err = %v, want a non-string key error", name, err)
		}
	}
}

func TestSpecYAMLReturnsACopy(t *testing.T) {
	a := SpecYAML()
	a[0] = 'X'
	if SpecYAML()[0] == 'X' {
		t.Error("SpecYAML exposes the embedded bytes")
	}
}
