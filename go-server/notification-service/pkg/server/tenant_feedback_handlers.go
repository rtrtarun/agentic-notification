package server

import (
	"errors"
	"net/http"

	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/tenant"
	"github.com/agentpulse/notification-service/pkg/util"
)

// v1FeedbackPath is the route of the per-user feedback endpoint.
const v1FeedbackPath = "/v1/feedback"

// tenantFeedbackRequest is the body of POST /v1/feedback.
type tenantFeedbackRequest struct {
	TenantID       string `json:"tenantId"`
	UserID         string `json:"userId"`
	NotificationID string `json:"notificationId"`
	TaskID         string `json:"taskId"`
	Signal         string `json:"signal"`
	SnoozeDuration string `json:"snoozeDuration"`
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotencyKey"`
}

// tenantFeedbackHandler serves POST /v1/feedback: one person's signal about a notification.
// It records the signal and answers 202; it never changes routing.
func (s *Server) tenantFeedbackHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
		return
	}
	var in tenantFeedbackRequest
	if !s.decodeStrictJSON(w, r, &in) {
		return
	}
	err := s.tenantFeedback.Record(r.Context(), feedback.TenantInput{
		TenantID: in.TenantID, UserID: in.UserID, NotificationID: in.NotificationID, TaskID: in.TaskID,
		Signal: in.Signal, SnoozeDuration: in.SnoozeDuration, Reason: in.Reason, IdempotencyKey: in.IdempotencyKey,
	})
	if err != nil {
		s.tenantFeedbackFailed(w, r, err)
		return
	}
	util.WriteJSON(w, http.StatusAccepted, map[string]string{"status": "recorded"})
}

// tenantFeedbackFailed maps a service error to a response. Validation messages name the field
// and never repeat the value; nothing about the person, the task or the reason is logged.
func (s *Server) tenantFeedbackFailed(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, feedback.ErrInvalid), errors.Is(err, tenant.ErrInvalid):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
	case errors.Is(err, feedback.ErrNotificationNotFound):
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: feedback.ErrNotificationNotFound.Error()})
	default:
		s.logFor(r.Context()).Error("tenant feedback request failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
}
