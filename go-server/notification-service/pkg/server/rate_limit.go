package server

import (
	"math"
	"net/http"
	"strconv"

	"github.com/agentpulse/notification-service/pkg/util"
)

// The route groups. Each group has its own bucket for each caller, so a flood on one group
// cannot use up another: a runaway agent does not block the GitHub webhook.
const (
	groupWebhook  = "webhook"
	groupEvents   = "events"
	groupNotify   = "notify"
	groupMCP      = "mcp"
	groupTraces   = "traces"
	groupV1Notify = "v1-notify"
	groupV1Writes = "v1-writes"
)

// The kinds of caller. They are the only part of a caller that is logged.
const (
	callerService   = "service"
	callerUser      = "user"
	callerGitHub    = "github"
	callerAnonymous = "anonymous"
)

const errRateLimited = "rate limit exceeded"

// rateLimited refuses a caller that used up its bucket of group, with 429 and Retry-After.
// It runs after authentication, so a wrong key uses no tokens, and before the body is
// decoded. It never reads the body, so it cannot know whether an event is critical: a
// refused request was never received, and the sender sends it again.
func (s *Server) rateLimited(group string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.limiter == nil {
			next(w, r)
			return
		}
		key, kind := s.caller(group, r)
		res, err := s.limiter.Allow(r.Context(), group+"|"+key)
		if err != nil {
			// Fail open: a broken limiter must not stop events, critical ones included.
			s.logFor(r.Context()).Warn("rate limiter unavailable; request allowed", "route", routeLabel(r.URL.Path), "error", err)
			next(w, r)
			return
		}
		if res.Allowed {
			next(w, r)
			return
		}
		route := routeLabel(r.URL.Path)
		s.metrics.RateLimited(route)
		if res.Report {
			s.logFor(r.Context()).Info("request rate limited", "route", route, "principal_kind", kind)
		}
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(res.RetryAfter.Seconds()))))
		util.WriteJSON(w, http.StatusTooManyRequests, util.ErrorResponse{Error: errRateLimited})
	}
}

// rateLimitedWrites is rateLimited for the requests that change data; reads are not limited.
func (s *Server) rateLimitedWrites(group string, next http.HandlerFunc) http.HandlerFunc {
	limited := s.rateLimited(group, next)
	return func(w http.ResponseWriter, r *http.Request) {
		if unsafeMethod(r.Method) {
			limited(w, r)
			return
		}
		next(w, r)
	}
}

// caller names who made the request, and its kind. The webhook has no principal: its
// signature was checked before the limiter runs.
func (s *Server) caller(group string, r *http.Request) (key, kind string) {
	if group == groupWebhook {
		return callerGitHub, callerGitHub
	}
	p, ok := principalFrom(r.Context())
	switch {
	case ok && p.workspace != nil:
		// Each hosted workspace has its own bucket, so one workspace cannot use up another's.
		return callerService + ":" + p.workspace.orgID, callerService
	case ok && !p.service:
		return callerUser + ":" + p.user.ID, callerUser
	case s.cfg.APIKey == "":
		// Only reachable with ALLOW_UNAUTHENTICATED_API.
		return callerAnonymous, callerAnonymous
	default:
		return callerService, callerService
	}
}
