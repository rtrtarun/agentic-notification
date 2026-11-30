package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/rules"
	"github.com/agentpulse/notification-service/pkg/tenant"
	"github.com/agentpulse/notification-service/pkg/util"
)

const v1RulesPrefix = "/v1/rules"

// unknownFieldPrefix starts the error encoding/json returns for a key the target lacks.
const unknownFieldPrefix = "json: unknown field "

// tenantRuleRequest is the body of POST /v1/rules.
type tenantRuleRequest struct {
	TenantID       string               `json:"tenantId"`
	Name           string               `json:"name"`
	AttentionClass string               `json:"attentionClass"`
	MatchAny       []policy.TenantMatch `json:"matchAny"`
	Channels       []string             `json:"channels"`
	BypassDigest   bool                 `json:"bypassDigest"`
}

// tenantRulesHandler routes the app integration's rules API.
//
//	POST   /v1/rules                    create; 201 {id}, also for an identical repeat
//	GET    /v1/rules?tenantId=          the tenant's rules in evaluation order
//	DELETE /v1/rules/{id}?tenantId=     remove one; another tenant's rule is 404
func (s *Server) tenantRulesHandler(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, v1RulesPrefix), "/")
	switch {
	case strings.Contains(id, "/"):
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: "not found"})
	case id == "" && r.Method == http.MethodPost:
		s.createTenantRule(w, r)
	case id == "" && r.Method == http.MethodGet:
		list, err := s.tenantRules.List(r.Context(), r.URL.Query().Get("tenantId"))
		if err != nil {
			s.tenantRuleFailed(w, r, err)
			return
		}
		if list == nil {
			list = []policy.TenantRule{} // "rules": [] rather than null
		}
		util.WriteJSON(w, http.StatusOK, map[string]any{"rules": list})
	case id != "" && r.Method == http.MethodDelete:
		tenantID := r.URL.Query().Get("tenantId")
		if err := s.tenantRules.Delete(r.Context(), tenantID, id); err != nil {
			s.tenantRuleFailed(w, r, err)
			return
		}
		s.auditChange(r, "tenant_rule.delete", tenantID+"/"+id, "")
		w.WriteHeader(http.StatusNoContent)
	default:
		util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
	}
}

func (s *Server) createTenantRule(w http.ResponseWriter, r *http.Request) {
	var in tenantRuleRequest
	if !s.decodeStrictJSON(w, r, &in) {
		return
	}
	rule, err := s.tenantRules.Create(r.Context(), policy.TenantRule{
		TenantID: in.TenantID, Name: in.Name, AttentionClass: in.AttentionClass,
		MatchAny: in.MatchAny, Channels: in.Channels, BypassDigest: in.BypassDigest,
	})
	if err != nil {
		s.tenantRuleFailed(w, r, err)
		return
	}
	s.auditChange(r, "tenant_rule.create", rule.TenantID+"/"+rule.ID, rule.Name)
	util.WriteJSON(w, http.StatusCreated, map[string]string{"id": rule.ID})
}

// decodeStrictJSON is decodeJSON that also refuses a key the request does not have, so a
// misspelt "attentionClass" or "eventTypes" cannot silently change what a rule does.
func (s *Server) decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit(s.cfg.MaxBodyBytes)))
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		util.WriteJSON(w, http.StatusRequestEntityTooLarge, util.ErrorResponse{Error: errTooLarge})
	case strings.HasPrefix(err.Error(), unknownFieldPrefix):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: "unknown field " + strings.TrimPrefix(err.Error(), unknownFieldPrefix)})
	default:
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: errInvalidPayload})
	}
	return false
}

func (s *Server) tenantRuleFailed(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, rules.ErrInvalid), errors.Is(err, tenant.ErrInvalid):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
	case errors.Is(err, rules.ErrNotFound):
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: rules.ErrNotFound.Error()})
	case errors.Is(err, rules.ErrConflict):
		util.WriteJSON(w, http.StatusConflict, util.ErrorResponse{Error: rules.ErrConflict.Error()})
	default:
		s.logFor(r.Context()).Error("tenant rule request failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
}
