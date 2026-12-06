package server

import (
	"errors"
	"net/http"

	"github.com/agentpulse/notification-service/pkg/preferences"
	"github.com/agentpulse/notification-service/pkg/tenant"
	"github.com/agentpulse/notification-service/pkg/util"
)

// tenantQuietHoursBody is a person's quiet hours on the wire.
type tenantQuietHoursBody struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	Timezone string `json:"timezone"`
}

// tenantPreferencesBody is a person's preferences on the wire. A null or missing field is
// cleared. On the way out, quietHours is null when off and mutedEventTypes is [] when none.
type tenantPreferencesBody struct {
	QuietHours      *tenantQuietHoursBody `json:"quietHours"`
	MutedEventTypes []string              `json:"mutedEventTypes"`
}

func (b tenantPreferencesBody) preferences() preferences.TenantPreferences {
	out := preferences.TenantPreferences{MutedEventTypes: b.MutedEventTypes}
	if q := b.QuietHours; q != nil {
		out.QuietHours = &preferences.TenantQuietHours{Start: q.Start, End: q.End, Timezone: q.Timezone}
	}
	return out
}

func tenantPreferencesResponse(p preferences.TenantPreferences) tenantPreferencesBody {
	out := tenantPreferencesBody{MutedEventTypes: p.MutedEventTypes}
	if out.MutedEventTypes == nil {
		out.MutedEventTypes = []string{}
	}
	if q := p.QuietHours; q != nil {
		out.QuietHours = &tenantQuietHoursBody{Start: q.Start, End: q.End, Timezone: q.Timezone}
	}
	return out
}

// tenantPreferencesHandler serves /v1/tenants/{tenantId}/users/{userId}/preferences.
//
//	PUT    replace the whole object (null or missing fields are cleared; nothing set deletes it)
//	GET    read it (404 when there is none)
//	DELETE remove it (204 also when there was none)
func (s *Server) tenantPreferencesHandler(w http.ResponseWriter, r *http.Request, tenantID, userID string) {
	switch r.Method {
	case http.MethodPut:
		var in tenantPreferencesBody
		if !s.decodeStrictJSON(w, r, &in) {
			return
		}
		stored, err := s.tenantPreferences.Replace(r.Context(), tenantID, userID, in.preferences())
		if err != nil {
			s.tenantPreferencesFailed(w, r, err)
			return
		}
		util.WriteJSON(w, http.StatusOK, tenantPreferencesResponse(stored))
	case http.MethodGet:
		p, err := s.tenantPreferences.Get(r.Context(), tenantID, userID)
		if err != nil {
			s.tenantPreferencesFailed(w, r, err)
			return
		}
		util.WriteJSON(w, http.StatusOK, tenantPreferencesResponse(p))
	case http.MethodDelete:
		if err := s.tenantPreferences.Delete(r.Context(), tenantID, userID); err != nil {
			s.tenantPreferencesFailed(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
	}
}

// tenantPreferencesFailed maps a preferences error to a response. The error text is sent
// only for validation errors, which name the field and never repeat the refused value.
// Nothing about the person or their choices is logged.
func (s *Server) tenantPreferencesFailed(w http.ResponseWriter, r *http.Request, err error) {
	var ve *preferences.ValidationError
	switch {
	case errors.As(err, &ve), errors.Is(err, tenant.ErrInvalid):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
	case errors.Is(err, preferences.ErrTenantNotFound):
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: preferences.ErrTenantNotFound.Error()})
	default:
		s.logFor(r.Context()).Error("tenant preferences request failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
}
