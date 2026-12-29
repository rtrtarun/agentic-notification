package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/agentpulse/notification-service/pkg/apidocs"
	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/orgs"
	"github.com/agentpulse/notification-service/pkg/util"
)

// statusRecorder remembers the first status code written. A handler that writes
// a body without calling WriteHeader implicitly answers 200.
type statusRecorder struct {
	http.ResponseWriter
	statusCode int
}

// Unwrap lets http.ResponseController reach the real writer, which streaming
// responses need to flush and to extend their write deadline.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) WriteHeader(code int) {
	if r.statusCode == 0 {
		r.statusCode = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.statusCode == 0 {
		r.statusCode = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// status returns the recorded code, or 200 if the handler wrote nothing.
func (r *statusRecorder) status() int {
	if r.statusCode == 0 {
		return http.StatusOK
	}
	return r.statusCode
}

// knownRoutes is the closed set of metric labels; anything else is "other" so
// scanners probing random paths cannot create unbounded label cardinality.
var knownRoutes = map[string]bool{
	"/notify": true, "/health": true, "/healthz": true, "/v1/tenants": true, "/v1/rules": true, "/v1/notify": true, v1FeedbackPath: true, v1LearningPrefix: true, "/v1/analytics": true, "/metrics": true, "/webhooks/github": true, "/feedback": true, "/events": true,
	inboxPrefix:      true,
	"/api/analytics": true, "/api/activity": true, "/api/rules": true, "/api/policies": true,
	"/api/channels": true, "/api/deliveries": true, "/api/auth": true, "/api/users": true, "/api/audit": true, "/api/overrides": true, "/api/digests": true, "/api/explain": true, "/api/attention": true, "/api/learning": true, "/api/events": true, "/api/mcp": true, "/api/traces": true, "/api/agents": true, "/api/me": true, "/api/integrations": true, "/api/preferences": true, "/api/stream": true, orgsPrefix: true, workspacePath: true, workspaceKeysPath: true,
	apidocs.DocsPath: true, apidocs.SpecPath: true,
}

// v1ActionsPrefix is the route of the action links, and actionsRouteLabel the only name it has in
// metrics, spans and logs: the real path holds the token, which is a secret.
const (
	v1ActionsPrefix   = "/v1/actions/"
	actionsRouteLabel = "/v1/actions/{token}"
)

func routeLabel(path string) string {
	if strings.HasPrefix(path, v1ActionsPrefix) {
		return actionsRouteLabel
	}
	// Ids in the path would otherwise make one label per notification.
	if path == inboxPrefix || strings.HasPrefix(path, inboxPrefix+"/") {
		return inboxPrefix
	}
	if strings.HasPrefix(path, workspaceKeysPath+"/") {
		return workspaceKeysPath
	}
	if knownRoutes[path] {
		return path
	}
	// The files of the API reference page share its label.
	if strings.HasPrefix(path, apidocs.DocsPath+"/") {
		return apidocs.DocsPath
	}
	// /v1/tenants/{tenantId}/... collapses to its collection: tenant and user ids are unbounded.
	if rest, ok := strings.CutPrefix(path, "/v1/"); ok {
		collection := "/v1/" + strings.SplitN(rest, "/", 2)[0]
		if knownRoutes[collection] {
			return collection
		}
		return "other"
	}
	// /api/rules/{id} and similar collapse to their collection for the same reason.
	if rest, ok := strings.CutPrefix(path, "/api/"); ok {
		collection := "/api/" + strings.SplitN(rest, "/", 2)[0]
		if knownRoutes[collection] {
			return collection
		}
	}
	return "other"
}

// logPath is the path written to the access log. Paths under /v1/ carry tenant and
// user ids (a user id can be an email address) and, later, action tokens, so they are
// logged as their route template, the same as the metric label. Other paths are
// logged as sent.
func logPath(path string) string {
	if strings.HasPrefix(path, "/v1/") {
		return routeLabel(path)
	}
	return path
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r)
		elapsed := time.Since(start)
		s.metrics.ObserveRequest(routeLabel(r.URL.Path), recorder.status(), elapsed)
		s.logFor(r.Context()).Info("request completed",
			"method", r.Method,
			"path", logPath(r.URL.Path),
			"http_status", recorder.status(),
			"duration_ms", elapsed.Milliseconds())
	})
}

// authMiddleware lets a request through when it carries the API key (services)
// or a valid sign-in session (people). A key that is sent but wrong is refused
// outright. A session cookie on a state-changing request must also carry the
// session's CSRF token. With no API key configured and no session, every
// request is refused unless ALLOW_UNAUTHENTICATED_API is set (fail closed).
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	service := principal{service: true}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := apiKeyFrom(r)
		if key != "" && s.cfg.APIKey != "" && validAPIKey(s.cfg.APIKey, key) {
			next.ServeHTTP(w, withPrincipal(r, service))
			return
		}
		if key != "" && s.orgs != nil && orgs.LooksLikeKey(key) {
			s.serveWorkspace(w, r, key, next)
			return
		}
		if key != "" && s.cfg.APIKey != "" {
			util.WriteJSON(w, http.StatusUnauthorized, util.ErrorResponse{Error: errBadAPIKey})
			return
		}
		if s.auth != nil {
			if c, err := r.Cookie(sessionCookie); err == nil {
				if user, sess, err := s.auth.Authenticate(r.Context(), c.Value); err == nil {
					if unsafeMethod(r.Method) && !auth.ValidCSRF(sess, r.Header.Get(csrfHeader)) {
						util.WriteJSON(w, http.StatusForbidden, util.ErrorResponse{Error: "missing or invalid csrf token"})
						return
					}
					s.serveSession(w, r, principal{user: user, session: sess}, next)
					return
				}
			}
		}
		if s.cfg.APIKey == "" {
			if !s.cfg.AllowUnauthenticated {
				util.WriteJSON(w, http.StatusServiceUnavailable, util.ErrorResponse{Error: "api key not configured"})
				return
			}
			next.ServeHTTP(w, withPrincipal(r, service))
			return
		}
		util.WriteJSON(w, http.StatusUnauthorized, util.ErrorResponse{Error: errBadAPIKey})
	})
}

// errBadAPIKey is the one answer for every key that does not work.
const errBadAPIKey = "missing or invalid api key"

// errNotForWorkspaces is the answer of a route that a hosted workspace cannot use yet.
const errNotForWorkspaces = "not available for hosted workspaces yet"

// serveWorkspace resolves the key of a hosted workspace and serves the request as that workspace.
// A workspace reaches only the routes that workspaceRoute allows (milestone 50, MVP path). Each
// other route answers 403, so a route that still reads the deployment's own workspace can never
// serve a hosted one. A route is allowed only when its handler reads workspaceViews, with a test
// that two workspaces cannot see each other's rows.
func (s *Server) serveWorkspace(w http.ResponseWriter, r *http.Request, key string, next http.Handler) {
	p, err := s.orgs.Authenticate(r.Context(), key)
	if errors.Is(err, orgs.ErrBadKey) {
		util.WriteJSON(w, http.StatusUnauthorized, util.ErrorResponse{Error: errBadAPIKey})
		return
	}
	if err != nil {
		s.logFor(r.Context()).Error("check workspace key failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
		return
	}
	if !workspaceRoute(r.Method, r.URL.Path) {
		util.WriteJSON(w, http.StatusForbidden, util.ErrorResponse{Error: errNotForWorkspaces})
		return
	}
	views, err := s.workspaceViewsFor(p.TenantID)
	if err != nil {
		s.logFor(r.Context()).Error("build workspace views failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
		return
	}
	next.ServeHTTP(w, withPrincipal(r, principal{workspace: &workspacePrincipal{
		orgID: p.OrgID, tenantID: p.TenantID, keyID: p.KeyID, views: views,
	}}))
}

// serveSession serves a signed-in person. A person of a hosted organisation acts for that
// workspace only: the person reaches the routes that workspaceSessionRoute allows, and reads only
// the rows of the workspace. A person of the deployment is served as before. The membership
// decides, not HOSTED_MODE, so a hosted person never falls back to the deployment's own workspace.
func (s *Server) serveSession(w http.ResponseWriter, r *http.Request, p principal, next http.Handler) {
	if s.orgs == nil {
		next.ServeHTTP(w, withPrincipal(r, p))
		return
	}
	ws, err := s.orgs.WorkspaceOf(r.Context(), p.user.ID)
	switch {
	case errors.Is(err, orgs.ErrNotFound):
		next.ServeHTTP(w, withPrincipal(r, p))
		return
	case errors.Is(err, orgs.ErrSuspended):
		util.WriteJSON(w, http.StatusForbidden, util.ErrorResponse{Error: errWorkspaceSuspended})
		return
	case err != nil:
		s.logFor(r.Context()).Error("find workspace of person failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
		return
	}
	if !s.orgs.Hosted() || !workspaceSessionRoute(r.Method, r.URL.Path) {
		util.WriteJSON(w, http.StatusForbidden, util.ErrorResponse{Error: errNotForWorkspaces})
		return
	}
	views, err := s.workspaceViewsFor(ws.TenantID)
	if err != nil {
		s.logFor(r.Context()).Error("build workspace views failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
		return
	}
	p.workspace = &workspacePrincipal{orgID: ws.OrgID, orgName: ws.OrgName, tenantID: ws.TenantID, role: ws.Role, views: views}
	next.ServeHTTP(w, withPrincipal(r, p))
}

// errWorkspaceSuspended is the answer to a person whose hosted organisation is suspended.
const errWorkspaceSuspended = "this workspace is suspended"

// apiKeyFrom returns the API key a request carries: X-API-Key, or else a Bearer token in
// Authorization. App integrations use the Bearer form.
func apiKeyFrom(r *http.Request) string {
	if key := r.Header.Get("X-API-Key"); key != "" {
		return key
	}
	if scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
		return strings.TrimSpace(token)
	}
	return ""
}

// validAPIKey compares in constant time. Hashing first makes both inputs the
// same length, so the comparison does not leak the length of the real key.
func validAPIKey(want, got string) bool {
	w, g := sha256.Sum256([]byte(want)), sha256.Sum256([]byte(got))
	return subtle.ConstantTimeCompare(w[:], g[:]) == 1
}

// corsMiddleware allows only origins listed in CORS_ALLOWED_ORIGINS. With an empty
// list no CORS headers are sent and browsers block cross-origin calls.
func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && originAllowed(s.cfg, origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-API-Key, Authorization, X-Request-ID, X-CSRF-Token")
			// Cookies cross origins only for an origin named exactly: a "*" entry never gets credentials.
			if originExact(s.cfg, origin) {
				w.Header().Set("Access-Control-Allow-Credentials", "true")
			}
			w.Header().Set("Access-Control-Expose-Headers", "X-Request-ID")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func originExact(cfg *config.Config, origin string) bool {
	for _, allowed := range cfg.CORSAllowedOrigins {
		if allowed != "*" && strings.EqualFold(allowed, origin) {
			return true
		}
	}
	return false
}

func originAllowed(cfg *config.Config, origin string) bool {
	for _, allowed := range cfg.CORSAllowedOrigins {
		if allowed == "*" || strings.EqualFold(allowed, origin) {
			return true
		}
	}
	return false
}

// timeoutMiddleware bounds a request, and so every query and delivery it starts.
func (s *Server) timeoutMiddleware(next http.Handler) http.Handler {
	timeout := s.cfg.RequestTimeout
	if timeout <= 0 {
		timeout = config.DefaultRequestTimeout
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// decodeJSON reads a size-limited JSON body into dst. On failure it writes the
// error response (413 when too large, 400 otherwise) and returns false.
func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := readJSON(w, r, s.cfg.MaxBodyBytes, dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			util.WriteJSON(w, http.StatusRequestEntityTooLarge, util.ErrorResponse{Error: errTooLarge})
			return false
		}
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: errInvalidPayload})
		return false
	}
	return true
}
