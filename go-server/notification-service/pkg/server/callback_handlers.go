package server

import (
	"errors"
	"net/http"

	"github.com/agentpulse/notification-service/pkg/callbacks"
	"github.com/agentpulse/notification-service/pkg/tenant"
	"github.com/agentpulse/notification-service/pkg/util"
)

// callbackBody is the request of PUT /v1/tenants/{tenantId}/callback.
type callbackBody struct {
	URL string `json:"url"`
}

// callbackHandler serves /v1/tenants/{tenantId}/callback.
//
//	PUT    set the URL (https, a host on ACTIONS_CALLBACK_ALLOWED_HOSTS); answers {url, updatedAt}
//	GET    read it (404 when there is none)
//	DELETE remove it (204 also when there was none)
func (s *Server) callbackHandler(w http.ResponseWriter, r *http.Request, tenantID string) {
	switch r.Method {
	case http.MethodPut:
		var in callbackBody
		if !s.decodeStrictJSON(w, r, &in) {
			return
		}
		cb, err := s.callbacks.Set(r.Context(), tenantID, in.URL)
		if err != nil {
			s.callbackFailed(w, r, err)
			return
		}
		// The audit trail names the host only: the path may hold a credential.
		s.auditChange(r, "tenant_callback.set", tenantID, callbacks.Host(cb.URL))
		util.WriteJSON(w, http.StatusOK, cb)
	case http.MethodGet:
		cb, err := s.callbacks.Get(r.Context(), tenantID)
		if err != nil {
			s.callbackFailed(w, r, err)
			return
		}
		util.WriteJSON(w, http.StatusOK, cb)
	case http.MethodDelete:
		if err := s.callbacks.Delete(r.Context(), tenantID); err != nil {
			s.callbackFailed(w, r, err)
			return
		}
		s.auditChange(r, "tenant_callback.delete", tenantID, "")
		w.WriteHeader(http.StatusNoContent)
	default:
		util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
	}
}

// callbackFailed maps a callbacks error to a response. The text is sent only for validation
// errors, which name the field and never repeat the refused URL. Nothing is logged but the
// failure of the store itself.
func (s *Server) callbackFailed(w http.ResponseWriter, r *http.Request, err error) {
	var ve *callbacks.ValidationError
	switch {
	case errors.As(err, &ve), errors.Is(err, tenant.ErrInvalid):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
	case errors.Is(err, callbacks.ErrNotFound):
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: callbacks.ErrNotFound.Error()})
	default:
		s.logFor(r.Context()).Error("callback request failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
}
