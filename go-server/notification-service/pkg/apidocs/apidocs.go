// Package apidocs serves the OpenAPI description of the service at /openapi.json and an
// interactive reference page (Swagger UI) at /docs. Every file is embedded in the binary,
// so the page works with no network access. The server mounts it only when
// API_DOCS_ENABLED is true.
package apidocs

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// DocsPath is the interactive reference page.
	DocsPath = "/docs"
	// SpecPath is the OpenAPI description, as JSON.
	SpecPath = "/openapi.json"

	assetPrefix = DocsPath + "/"
	indexAsset  = "index.html"

	// contentSecurityPolicy lets the page load only its own files. Swagger UI sets inline
	// style attributes and uses data: images for its icons; it needs no eval.
	contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
	allowedMethods = "GET, HEAD"
)

//go:embed openapi.yaml
var specYAML []byte

//go:embed assets
var assetFS embed.FS

// assetTypes is the closed set of files served under /docs/. Nothing else is served.
var assetTypes = map[string]string{
	"swagger-ui-bundle.js": "text/javascript; charset=utf-8",
	"swagger-ui.css":       "text/css; charset=utf-8",
	"init.js":              "text/javascript; charset=utf-8",
}

// SpecYAML returns the OpenAPI description as it is written in openapi.yaml.
func SpecYAML() []byte { return bytes.Clone(specYAML) }

// SpecJSON returns the OpenAPI description converted to JSON.
func SpecJSON() ([]byte, error) {
	var doc any
	if err := yaml.Unmarshal(specYAML, &doc); err != nil {
		return nil, fmt.Errorf("parse openapi.yaml: %w", err)
	}
	value, err := jsonValue(doc)
	if err != nil {
		return nil, fmt.Errorf("convert openapi.yaml: %w", err)
	}
	out, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode openapi.json: %w", err)
	}
	return out, nil
}

// jsonValue makes a decoded YAML value safe for encoding/json: every map key must be a string.
func jsonValue(v any) (any, error) {
	switch t := v.(type) {
	case map[string]any:
		for k, item := range t {
			conv, err := jsonValue(item)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			t[k] = conv
		}
		return t, nil
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			key, ok := k.(string)
			if !ok {
				return nil, fmt.Errorf("map key %v is not a string", k)
			}
			conv, err := jsonValue(item)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			out[key] = conv
		}
		return out, nil
	case []any:
		for i, item := range t {
			conv, err := jsonValue(item)
			if err != nil {
				return nil, fmt.Errorf("[%d]: %w", i, err)
			}
			t[i] = conv
		}
		return t, nil
	default:
		return v, nil
	}
}

// Handler serves the reference page, its files and the description. Mount it on both
// DocsPath and DocsPath+"/" and on SpecPath.
type Handler struct {
	spec  []byte
	index []byte
}

// New returns a Handler. It fails when the embedded description does not parse.
func New() (*Handler, error) {
	spec, err := SpecJSON()
	if err != nil {
		return nil, err
	}
	index, err := assetFS.ReadFile("assets/" + indexAsset)
	if err != nil {
		return nil, fmt.Errorf("read docs page: %w", err)
	}
	return &Handler{spec: spec, index: index}, nil
}

// ServeHTTP answers GET and HEAD only.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", allowedMethods)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	header := w.Header()
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "no-cache")
	switch path := r.URL.Path; {
	case path == SpecPath:
		header.Set("Content-Type", "application/json")
		_, _ = w.Write(h.spec)
	case path == DocsPath || path == assetPrefix:
		h.writePage(w, "text/html; charset=utf-8", h.index)
	case strings.HasPrefix(path, assetPrefix):
		name := strings.TrimPrefix(path, assetPrefix)
		contentType, ok := assetTypes[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		body, err := assetFS.ReadFile("assets/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		h.writePage(w, contentType, body)
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) writePage(w http.ResponseWriter, contentType string, body []byte) {
	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Content-Security-Policy", contentSecurityPolicy)
	header.Set("X-Frame-Options", "DENY")
	header.Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(body) //nolint:gosec // body is an embedded file chosen from a closed list, never request data
}
