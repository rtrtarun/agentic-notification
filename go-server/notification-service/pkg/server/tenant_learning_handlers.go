package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/agentpulse/notification-service/pkg/appnotify"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/learning"
	"github.com/agentpulse/notification-service/pkg/tenant"
	"github.com/agentpulse/notification-service/pkg/util"
)

// Routes of the app learning API. The route label in metrics, logs and spans is /v1/learning.
const (
	v1LearningPrefix      = "/v1/learning"
	v1SuggestionsPath     = "/v1/learning/suggestions"
	suggestionDecisionEnd = "decision"
)

// initTenantLearning builds the service behind /v1/learning/suggestions over the tuner, whose
// snapshot it refreshes after a decision. Counted evidence comes from the tenant's feedback:
// one grouped query on PostgreSQL, a count over the memory store without a database.
func (s *Server) initTenantLearning(app learning.TenantAdjustmentRepository) {
	var counter learning.EvidenceCounter
	if pg, ok := s.feedbackStore.(*feedback.PostgresStore); ok {
		counter = pg
	} else if store, ok := s.feedbackStore.(feedback.TenantStore); ok {
		if events, ok := s.eventRepo.(feedback.TenantEvents); ok {
			counter = feedback.NewTenantSignalCounter(store, events)
		}
	}
	if counter == nil {
		counter = noEvidence{}
	}
	s.tenantLearning = learning.NewAppSuggestions(app, s.rules, s.tenantRules, counter, s.tuner.RefreshSnapshot, learning.AppSuggestionConfig{
		DefaultSource: appnotify.DefaultSource,
		MaxDelta:      s.tuner.Config().MaxAdjustment,
		Lookback:      s.tuner.Config().Lookback,
	}).WithLogger(s.logger)
}

// noEvidence counts nothing. It stands in when the stores cannot count, which the standard
// wiring never allows.
type noEvidence struct{}

func (noEvidence) CountTenantSignals(context.Context, string, time.Time) (map[feedback.SignalScope]feedback.SignalCounts, error) {
	return nil, nil
}

// tenantSuggestionRequest is the body of POST /v1/learning/suggestions.
type tenantSuggestionRequest struct {
	TenantID     string `json:"tenantId"`
	EventPattern struct {
		Source    string `json:"source"`
		EventType string `json:"eventType"`
	} `json:"eventPattern"`
	Delta       int    `json:"delta"`
	SignalCount int    `json:"signalCount"`
	Rationale   string `json:"rationale"`
}

// tenantDecisionRequest is the body of POST /v1/learning/suggestions/{id}/decision.
type tenantDecisionRequest struct {
	TenantID  string `json:"tenantId"`
	Decision  string `json:"decision"`
	DecidedBy string `json:"decidedBy"`
}

// tenantLearningHandler routes the app integration's learning API. It needs the API key like
// the rest of /v1; the console has no part in these decisions.
//
//	POST /v1/learning/suggestions                   propose a bounded score shift; 201, also for an identical repeat
//	GET  /v1/learning/suggestions?tenantId=&status= the tenant's suggestions, newest first
//	POST /v1/learning/suggestions/{id}/decision     approve, reject or retire; another tenant's id is 404
func (s *Server) tenantLearningHandler(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, v1SuggestionsPath), "/")
	switch {
	case rest == "" && r.Method == http.MethodPost:
		s.submitTenantSuggestion(w, r)
	case rest == "" && r.Method == http.MethodGet:
		s.listTenantSuggestions(w, r)
	case rest == "":
		util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
	default:
		id, end, ok := strings.Cut(rest, "/")
		if !ok || id == "" || end != suggestionDecisionEnd {
			util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: "not found"})
			return
		}
		if r.Method != http.MethodPost {
			util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
			return
		}
		s.decideTenantSuggestion(w, r, id)
	}
}

func (s *Server) submitTenantSuggestion(w http.ResponseWriter, r *http.Request) {
	var in tenantSuggestionRequest
	if !s.decodeStrictJSON(w, r, &in) {
		return
	}
	sug, err := s.tenantLearning.Submit(r.Context(), learning.SubmitInput{
		TenantID: in.TenantID, Source: in.EventPattern.Source, EventType: in.EventPattern.EventType,
		Delta: in.Delta, SignalCount: in.SignalCount, Rationale: in.Rationale,
	})
	if err != nil {
		s.tenantLearningFailed(w, r, err)
		return
	}
	s.auditAs(r, appAuditActor(r), "tenant_learning.submit", sug.TenantID+"/"+sug.ID, sug.Status)
	util.WriteJSON(w, http.StatusCreated, map[string]any{"suggestion": sug})
}

func (s *Server) listTenantSuggestions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	list, err := s.tenantLearning.List(r.Context(), q.Get("tenantId"), q.Get("status"))
	if err != nil {
		s.tenantLearningFailed(w, r, err)
		return
	}
	util.WriteJSON(w, http.StatusOK, map[string]any{"suggestions": list})
}

func (s *Server) decideTenantSuggestion(w http.ResponseWriter, r *http.Request, id string) {
	var in tenantDecisionRequest
	if !s.decodeStrictJSON(w, r, &in) {
		return
	}
	sug, err := s.tenantLearning.Decide(r.Context(), in.TenantID, id, in.Decision, in.DecidedBy)
	if err != nil {
		s.auditRefusedDecision(r, in, id, err)
		s.tenantLearningFailed(w, r, err)
		return
	}
	// The audit actor is the credential that called, marked as an app. The admin's name is the
	// app's own claim, so it goes in the detail, never in the actor column where a console
	// admin's name would look genuine.
	s.auditAs(r, appAuditActor(r), "tenant_learning."+in.Decision, sug.TenantID+"/"+sug.ID, "status="+sug.Status+" decidedBy="+in.DecidedBy)
	util.WriteJSON(w, http.StatusOK, map[string]any{"suggestion": sug})
}

// tenantLearningFailed maps a service error to a response. Validation messages name the field
// and never repeat a value; nothing about the tenant, the person or the app's text is logged.
func (s *Server) tenantLearningFailed(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, learning.ErrInvalidSuggestion), errors.Is(err, tenant.ErrInvalid):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
	case errors.Is(err, learning.ErrTuneGuardrail):
		util.WriteJSON(w, http.StatusForbidden, util.ErrorResponse{Error: learning.ErrTuneGuardrail.Error()})
	case errors.Is(err, learning.ErrAdjustmentNotFound):
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: "suggestion not found"})
	case errors.Is(err, learning.ErrSuggestionConflict), errors.Is(err, learning.ErrWrongState):
		util.WriteJSON(w, http.StatusConflict, util.ErrorResponse{Error: err.Error()})
	default:
		s.logFor(r.Context()).Error("tenant learning request failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
}

// Audit vocabulary of the app learning API.
const (
	appAuditPrefix       = "app:"
	refusedAuditSuffix   = ".refused"
	maxAuditTargetIDChar = 64
)

// appAuditActor names the caller of an app endpoint as an app, so it cannot be mistaken for a
// console user.
func appAuditActor(r *http.Request) string { return appAuditPrefix + actorOf(r) }

func (s *Server) auditAs(r *http.Request, actor, action, target, detail string) {
	if s.auth != nil {
		s.auth.AuditEvent(r.Context(), actor, action, target, s.clientAddress(r), detail)
	}
}

// auditRefusedDecision records a decision the service refused (guardrail, unknown id, wrong state).
// The detail is the outcome only: no rationale, no evidence and no decider. The target is the
// tenant and id the request named, the same shape a success has, with the id cut to a safe length.
// Validation failures and server faults are not audited here: nothing was decided.
func (s *Server) auditRefusedDecision(r *http.Request, in tenantDecisionRequest, id string, err error) {
	var outcome string
	switch {
	case errors.Is(err, learning.ErrTuneGuardrail):
		outcome = "outcome=guardrail"
	case errors.Is(err, learning.ErrAdjustmentNotFound):
		outcome = "outcome=not_found"
	case errors.Is(err, learning.ErrWrongState):
		outcome = "outcome=wrong_state"
	default:
		return
	}
	if len(id) > maxAuditTargetIDChar {
		id = strings.ToValidUTF8(id[:maxAuditTargetIDChar], "")
	}
	s.auditAs(r, appAuditActor(r), "tenant_learning."+in.Decision+refusedAuditSuffix, in.TenantID+"/"+id, outcome)
}
