package server

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/recipients"
	"github.com/agentpulse/notification-service/pkg/util"
)

const (
	// meDeliveryPath shows where the personal messages of the signed-in person go.
	meDeliveryPath = "/api/me/delivery"
	// meDeliveryTestPath sends a test message to the signed-in person.
	meDeliveryTestPath = meDeliveryPath + "/test"
)

// meDeliveryHandler shows where the personal messages of the signed-in person go.
//
//	GET /api/me/delivery
func (s *Server) meDeliveryHandler(w http.ResponseWriter, r *http.Request) {
	id, _, ok := s.person(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	status, err := s.personal.Status(r.Context(), id)
	if err != nil {
		s.logFor(r.Context()).Error("read personal delivery failed", "error", delivery.RedactError(err))
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
		return
	}
	s.logLookupFailure(r, status.LookupErr)
	util.WriteJSON(w, http.StatusOK, status)
}

// meDeliveryTestHandler queues a test message for the signed-in person. The body is optional.
//
//	POST /api/me/delivery/test   {"channels":["email","slack"]}
func (s *Server) meDeliveryTestHandler(w http.ResponseWriter, r *http.Request) {
	id, _, ok := s.person(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	var in struct {
		Channels []string `json:"channels"`
	}
	if err := readJSON(w, r, s.cfg.MaxBodyBytes, &in); err != nil && !errors.Is(err, io.EOF) {
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: errInvalidPayload})
		return
	}
	result, err := s.personal.Test(r.Context(), id, in.Channels)
	var tooSoon *recipients.TooSoonError
	switch {
	case err == nil:
		s.logLookupFailure(r, result.LookupErr)
		util.WriteJSON(w, http.StatusAccepted, result)
	case errors.Is(err, recipients.ErrUnknownChannel):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
	case errors.Is(err, recipients.ErrOff):
		util.WriteJSON(w, http.StatusConflict, util.ErrorResponse{Error: err.Error()})
	case errors.Is(err, recipients.ErrNoDispatcher):
		util.WriteJSON(w, http.StatusServiceUnavailable, util.ErrorResponse{Error: err.Error()})
	case errors.As(err, &tooSoon):
		w.Header().Set("Retry-After", strconv.Itoa(tooSoon.RetryAfterSeconds))
		util.WriteJSON(w, http.StatusTooManyRequests, util.ErrorResponse{Error: err.Error()})
	default:
		s.logFor(r.Context()).Error("send personal test failed", "error", delivery.RedactError(err))
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
}

func (s *Server) logLookupFailure(r *http.Request, err error) {
	if err != nil {
		s.logFor(r.Context()).Warn("slack lookup failed", "error", delivery.RedactError(err))
	}
}
