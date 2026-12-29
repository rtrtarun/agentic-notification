package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/agentpulse/notification-service/pkg/agentevents"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/tenant"
	"github.com/agentpulse/notification-service/pkg/traces"
	"github.com/agentpulse/notification-service/pkg/util"
)

const (
	apiEventsPath  = "/api/events"
	tracesPrefix   = "/api/traces"
	defaultTraces  = 30
	maxTracesLimit = 100
)

// apiEventsHandler is the front door for events that do not come from GitHub, such as the
// steps of an AI agent. It goes through exactly the same pipeline as a webhook: the same
// rules, deduplication, preferences, budget and delivery.
//
//	POST /api/events   one step (see agentevents.Input); 202 when accepted, 200 {"status":"duplicate"} for a repeated id
//	GET  /api/events   the most recent events, newest first; ?traceId= narrows to one run, ?limit= bounds the list
func (s *Server) apiEventsHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.eventsHandler(w, r)
	case http.MethodPost:
		var in agentevents.Input
		if !s.decodeJSON(w, r, &in) {
			return
		}
		s.ingestAgentEvent(w, r, in)
	default:
		util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
	}
}

func (s *Server) ingestAgentEvent(w http.ResponseWriter, r *http.Request, in agentevents.Input) {
	evt, err := agentevents.Normalize(in)
	if err != nil {
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
		return
	}
	if p, ok := principalFrom(r.Context()); ok && p.workspace != nil {
		evt = hostedEvent(evt, p.workspace.tenantID)
	}
	result, err := s.eventPipeline.Handle(r.Context(), evt)
	if errors.Is(err, pipeline.ErrDuplicateDelivery) {
		util.WriteJSON(w, http.StatusOK, map[string]string{"status": "duplicate", "eventId": evt.ID})
		return
	}
	if errors.Is(err, pipeline.ErrDeliveryInProgress) {
		writeDeliveryInProgress(w)
		return
	}
	if err != nil {
		s.logFor(r.Context()).Error("pipeline failed", "event_id", evt.ID, "event_type", evt.EventType, "error", delivery.RedactError(err))
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
		return
	}
	s.logFor(r.Context()).Info("agent event processed", "event_id", result.ID, "trace_id", result.TraceID,
		"attention_class", result.AttentionClass, "decision_status", result.DecisionState.Status)
	util.WriteJSON(w, http.StatusAccepted, map[string]any{
		"status": "accepted", "eventId": result.ID, "traceId": result.TraceID,
		"attentionClass": result.AttentionClass, "decisionState": result.DecisionState,
	})
}

// tracesHandler reads agent runs.
//
//	GET /api/traces          recent runs with duration, steps, retries, tokens, cost, worst attention class and status
//	GET /api/traces/{id}     one run: its ordered steps, each with the decision the platform made for it
func (s *Server) tracesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, tracesPrefix), "/")
	if rest != "" {
		s.traceHandler(w, r, rest)
		return
	}
	limit := defaultTraces
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxTracesLimit {
			util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: "limit must be between 1 and " + strconv.Itoa(maxTracesLimit)})
			return
		}
		limit = n
	}
	events := s.eventsFor(r.Context())
	ids, err := events.RecentTraceIDs(r.Context(), limit)
	if err != nil {
		s.traceReadFailed(w, r, err)
		return
	}
	steps, err := events.TraceSteps(r.Context(), ids)
	if err != nil {
		s.traceReadFailed(w, r, err)
		return
	}
	all := traces.Group(steps)
	summaries := make([]traces.Summary, 0, len(all))
	for _, t := range all {
		summaries = append(summaries, t.Summary)
	}
	util.WriteJSON(w, http.StatusOK, map[string]any{"traces": summaries})
}

// traceHandler answers GET /api/traces/{id} with every step of one run.
func (s *Server) traceHandler(w http.ResponseWriter, r *http.Request, id string) {
	if strings.Contains(id, "/") {
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: "not found"})
		return
	}
	steps, err := s.eventsFor(r.Context()).TraceSteps(r.Context(), []string{id})
	if err != nil {
		s.traceReadFailed(w, r, err)
		return
	}
	t, ok := traces.Find(steps, id)
	if !ok {
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: "trace not found"})
		return
	}
	util.WriteJSON(w, http.StatusOK, t)
}

func (s *Server) traceReadFailed(w http.ResponseWriter, r *http.Request, err error) {
	s.logFor(r.Context()).Error("read traces failed", "error", err)
	util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
}

// hostedEvent puts an event of a hosted workspace in the workspace's tenant (milestone 50, MVP
// step 4). The id becomes tenant.EventID of the tenant and the id, and so does the parent id. Thus two workspaces can use the same ids, and no workspace can find or
// block an event of another with its id. The steps of one run stay linked.
func hostedEvent(evt event.Event, tenantID string) event.Event {
	evt.TenantID = tenantID
	evt.ID = tenant.EventID(tenantID, evt.ID)
	if evt.ParentEventID != "" {
		evt.ParentEventID = tenant.EventID(tenantID, evt.ParentEventID)
	}
	return evt
}
