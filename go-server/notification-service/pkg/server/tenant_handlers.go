package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/agentpulse/notification-service/pkg/contacts"
	"github.com/agentpulse/notification-service/pkg/tenant"
	"github.com/agentpulse/notification-service/pkg/util"
)

const v1TenantsPrefix = "/v1/tenants"

// serviceOnly refuses a request that was not made with the API key. The /v1 API is for app
// backends; a signed-in person's session does not reach it.
func (s *Server) serviceOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if p, ok := principalFrom(r.Context()); !ok || !p.service {
			util.WriteJSON(w, http.StatusUnauthorized, util.ErrorResponse{Error: "missing or invalid api key"})
			return
		}
		next(w, r)
	}
}

// contactBody is a contact on the wire: a field that is null or missing is cleared.
type contactBody struct {
	Email       *string `json:"email"`
	SlackUserID *string `json:"slackUserId"`
	Phone       *string `json:"phone"`
}

func (b contactBody) contact() contacts.Contact {
	return contacts.Contact{Email: deref(b.Email), SlackUserID: deref(b.SlackUserID), Phone: deref(b.Phone)}
}

func contactResponse(c contacts.Contact) contactBody {
	return contactBody{Email: nullIfEmpty(c.Email), SlackUserID: nullIfEmpty(c.SlackUserID), Phone: nullIfEmpty(c.Phone)}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// tenantsHandler routes /v1/tenants/{tenantId}/callback, and
// /v1/tenants/{tenantId}/users/{userId}/{resource} by its last
// path segment: "contact", "preferences" or "in-app-feed". Anything else is 404.
func (s *Server) tenantsHandler(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, v1TenantsPrefix+"/"), "/")
	if len(parts) == 2 && parts[1] == "callback" {
		s.callbackHandler(w, r, parts[0])
		return
	}
	if len(parts) != 4 || parts[1] != "users" {
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: "not found"})
		return
	}
	tenantID, userID := parts[0], parts[2]
	switch parts[3] {
	case "contact":
		s.contactHandler(w, r, tenantID, userID)
	case "preferences":
		s.tenantPreferencesHandler(w, r, tenantID, userID)
	case inAppFeedSegment:
		s.inAppFeedHandler(w, r, tenantID, userID)
	default:
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: "not found"})
	}
}

// contactHandler serves /v1/tenants/{tenantId}/users/{userId}/contact.
//
//	PUT    replace the whole contact (null or missing fields are cleared; all empty deletes it)
//	GET    read it (404 when there is none)
//	DELETE remove it
func (s *Server) contactHandler(w http.ResponseWriter, r *http.Request, tenantID, userID string) {
	switch r.Method {
	case http.MethodPut:
		var in contactBody
		if !s.decodeJSON(w, r, &in) {
			return
		}
		c := in.contact()
		if err := s.contacts.Replace(r.Context(), tenantID, userID, c); err != nil {
			s.contactFailed(w, r, err)
			return
		}
		util.WriteJSON(w, http.StatusOK, contactResponse(c))
	case http.MethodGet:
		c, err := s.contacts.Get(r.Context(), tenantID, userID)
		if err != nil {
			s.contactFailed(w, r, err)
			return
		}
		util.WriteJSON(w, http.StatusOK, contactResponse(c))
	case http.MethodDelete:
		if err := s.contacts.Delete(r.Context(), tenantID, userID); err != nil {
			s.contactFailed(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		util.WriteJSON(w, http.StatusMethodNotAllowed, util.ErrorResponse{Error: errMethod})
	}
}

// contactFailed maps a contacts error to a response. The error text is sent only for
// validation errors, which hold field names and never the value that was refused.
func (s *Server) contactFailed(w http.ResponseWriter, r *http.Request, err error) {
	var ve *contacts.ValidationError
	switch {
	case errors.As(err, &ve), errors.Is(err, tenant.ErrInvalid):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
	case errors.Is(err, contacts.ErrNotFound):
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: "contact not found"})
	default:
		s.logFor(r.Context()).Error("contact request failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
}
