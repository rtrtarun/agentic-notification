package server

import (
	"errors"
	"net/http"

	"github.com/agentpulse/notification-service/pkg/feed"
	"github.com/agentpulse/notification-service/pkg/tenant"
	"github.com/agentpulse/notification-service/pkg/util"
)

// inAppFeedSegment is the last path segment of the in-app feed route.
const inAppFeedSegment = "in-app-feed"

// inAppFeedHandler serves GET /v1/tenants/{tenantId}/users/{userId}/in-app-feed?limit=&cursor=:
// one person's in-app items, newest first. It decodes, calls the service once and encodes. The
// answer holds signed action links (secrets for that person), so nothing about it is logged.
func (s *Server) inAppFeedHandler(w http.ResponseWriter, r *http.Request, tenantID, userID string) {
	if r.Method != http.MethodGet {
		util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
		return
	}
	q := r.URL.Query()
	page, err := s.inAppFeed.List(r.Context(), feed.Query{
		TenantID: tenantID, UserID: userID, Limit: q.Get("limit"), Cursor: q.Get("cursor"),
	})
	if err != nil {
		s.inAppFeedFailed(w, r, err)
		return
	}
	util.WriteJSON(w, http.StatusOK, page)
}

// inAppFeedFailed maps a feed error to a response. Validation messages name the field and never
// repeat the refused value; a store failure is logged without ids, titles or links.
func (s *Server) inAppFeedFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, feed.ErrInvalid) || errors.Is(err, tenant.ErrInvalid) {
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
		return
	}
	s.logFor(r.Context()).Error("in-app feed request failed", "error", err)
	util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
}
