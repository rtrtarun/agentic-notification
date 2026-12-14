package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/agentpulse/notification-service/pkg/insights"
	"github.com/agentpulse/notification-service/pkg/tenant"
	"github.com/agentpulse/notification-service/pkg/util"
)

// v1AnalyticsFeedbackPath is the route of the tenant feedback report. Its metric and log label is
// the collection "/v1/analytics": the tenant id travels in the query and is never logged.
const v1AnalyticsFeedbackPath = "/v1/analytics/feedback"

// tenantFeedbackAnalyticsHandler serves GET /v1/analytics/feedback?tenantId=&since=: for one
// tenant, counts of delivered, acted, dismissed, muted and snoozed notifications and distinct
// users, by event type and label. It only reads.
func (s *Server) tenantFeedbackAnalyticsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	query := r.URL.Query()
	tenantID := query.Get("tenantId")
	if err := tenant.ValidateExternal(tenantID); err != nil {
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
		return
	}
	var since time.Time
	if raw := query.Get("since"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: "since must be an RFC 3339 time, such as 2026-11-01T00:00:00Z"})
			return
		}
		since = parsed
	}
	report, err := s.tenantAnalytics.Report(r.Context(), tenantID, since)
	switch {
	case err == nil:
		util.WriteJSON(w, http.StatusOK, report)
	case errors.Is(err, insights.ErrInvalidFeedbackQuery):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
	default:
		// The tenant id is not logged.
		s.logFor(r.Context()).Error("tenant feedback analytics failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
}
