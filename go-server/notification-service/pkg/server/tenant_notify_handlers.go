package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/agentpulse/notification-service/pkg/appnotify"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/util"
)

const (
	v1NotifyPath = "/v1/notify"
	// retryAfterSeconds is what Retry-After says on a 503: the app's client retries 5xx, and
	// whatever failed (a store, the inline email of a critical event) is usually short-lived.
	retryAfterSeconds = 5
)

// notifyResponse is the answer to POST /v1/notify.
type notifyResponse struct {
	ID             string `json:"id"`
	Duplicate      bool   `json:"duplicate"`
	AttentionClass string `json:"attentionClass"`
	DecisionStatus string `json:"decisionStatus"`
}

// tenantNotifyHandler serves POST /v1/notify: one notification for one person of an app
// tenant, decided by the attention pipeline. It decodes, calls Submit and encodes.
//
//	202 {id, duplicate:false, attentionClass, decisionStatus}   accepted and decided
//	200 {id, duplicate:true,  attentionClass, decisionStatus}   key seen before (the stored values)
//	400 the body is invalid (the error names the field)
//	503 + Retry-After: the same critical event is being sent right now
//	503 + Retry-After: a failure the caller should retry; a critical event whose inline email
//	    failed is stored nowhere, so the retry delivers it
func (s *Server) tenantNotifyHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
		return
	}
	var req appnotify.Request
	if !s.decodeNotifyRequest(w, r, &req) {
		return
	}
	res, err := s.appNotify.Submit(r.Context(), req)
	if err != nil {
		s.notifyFailed(w, r, err)
		return
	}
	status := http.StatusAccepted
	if res.Duplicate {
		status = http.StatusOK
	}
	util.WriteJSON(w, status, notifyResponse{
		ID: res.ID, Duplicate: res.Duplicate, AttentionClass: res.AttentionClass, DecisionStatus: res.DecisionStatus,
	})
}

// decodeNotifyRequest is decodeStrictJSON, except that a value of the wrong type names its field.
func (s *Server) decodeNotifyRequest(w http.ResponseWriter, r *http.Request, dst *appnotify.Request) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit(s.cfg.MaxBodyBytes)))
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	var wrongType *json.UnmarshalTypeError
	switch {
	case errors.As(err, &tooLarge):
		util.WriteJSON(w, http.StatusRequestEntityTooLarge, util.ErrorResponse{Error: errTooLarge})
	case strings.HasPrefix(err.Error(), unknownFieldPrefix):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: "unknown field " + strings.TrimPrefix(err.Error(), unknownFieldPrefix)})
	case errors.As(err, &wrongType) && wrongType.Field != "":
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: wrongType.Field + ": must be a " + jsonKind(wrongType.Type.Kind().String())})
	default:
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: errInvalidPayload})
	}
	return false
}

// jsonKind names a Go kind the way JSON does.
func jsonKind(kind string) string {
	switch kind {
	case "map", "struct":
		return "JSON object"
	case "slice":
		return "JSON array"
	case "bool":
		return "JSON boolean"
	}
	return "JSON string"
}

// notifyFailed answers a failed Submit: 400 for a request that is wrong, 503 with Retry-After
// for everything else. It never answers 500 or 429, which the app's client does not retry as
// it does 503. The log line carries the request id and the error with addresses and URLs
// masked; the response says nothing about the cause.
func (s *Server) notifyFailed(w http.ResponseWriter, r *http.Request, err error) {
	if appnotify.IsInvalid(err) {
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
		return
	}
	if errors.Is(err, pipeline.ErrDeliveryInProgress) {
		writeDeliveryInProgress(w)
		return
	}
	s.logFor(r.Context()).Error("tenant notify failed", "error", delivery.RedactError(err))
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds))
	util.WriteJSON(w, http.StatusServiceUnavailable, util.ErrorResponse{Error: "temporarily unavailable, retry"})
}
