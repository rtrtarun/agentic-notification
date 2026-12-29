package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/orgs"
	"github.com/agentpulse/notification-service/pkg/util"
)

const (
	orgsPrefix    = "/api/orgs"
	workspacePath = "/api/workspace"

	// defaultWorkspaceName is the name of the deployment's own workspace.
	defaultWorkspaceName = "This deployment"
)

// workspaceView is the answer of GET /api/workspace.
type workspaceView struct {
	OrgID  string `json:"orgId"`
	Name   string `json:"name"`
	Hosted bool   `json:"hosted"`
}

// workspaceHandler tells the caller which workspace it acts for.
//
//	GET /api/workspace   {orgId, name, hosted}
func (s *Server) workspaceHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	p, _ := principalFrom(r.Context())
	if p.workspace == nil {
		util.WriteJSON(w, http.StatusOK, workspaceView{OrgID: event.DefaultTenant, Name: defaultWorkspaceName})
		return
	}
	org, err := s.orgs.GetOrg(r.Context(), p.workspace.orgID)
	if err != nil {
		s.orgsFailed(w, r, "get workspace", err)
		return
	}
	util.WriteJSON(w, http.StatusOK, workspaceView{OrgID: org.ID, Name: org.Name, Hosted: true})
}

// orgsHandler routes the hosted organisations. Only an operator uses these routes.
//
//	POST   /api/orgs                    make an organisation (HOSTED_MODE=on)
//	GET    /api/orgs                    every organisation
//	PATCH  /api/orgs/{id}               change the name or status
//	POST   /api/orgs/{id}/keys          make a key; the key is in the answer one time
//	GET    /api/orgs/{id}/keys          the keys, with no secrets
//	DELETE /api/orgs/{id}/keys/{keyId}  revoke a key
func (s *Server) orgsHandler(w http.ResponseWriter, r *http.Request) {
	if p, ok := principalFrom(r.Context()); !ok || !p.operator() {
		util.WriteJSON(w, http.StatusForbidden, util.ErrorResponse{Error: "only an operator manages organisations"})
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, orgsPrefix), "/")
	parts := strings.Split(rest, "/")
	switch {
	case rest == "":
		s.orgsCollection(w, r)
	case len(parts) == 1:
		s.orgItem(w, r, parts[0])
	case len(parts) == 2 && parts[1] == "keys":
		s.orgKeys(w, r, parts[0])
	case len(parts) == 3 && parts[1] == "keys":
		if r.Method != http.MethodDelete {
			methodNotAllowed(w, http.MethodDelete)
			return
		}
		if err := s.orgs.RevokeKey(r.Context(), parts[0], parts[2]); err != nil {
			s.orgsFailed(w, r, "revoke key", err)
			return
		}
		s.auditChange(r, "org.key.revoke", parts[0], parts[2])
		w.WriteHeader(http.StatusNoContent)
	default:
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: orgs.ErrNotFound.Error()})
	}
}

func (s *Server) orgsCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.orgs.ListOrgs(r.Context())
		if err != nil {
			s.orgsFailed(w, r, "list organisations", err)
			return
		}
		util.WriteJSON(w, http.StatusOK, map[string]any{"orgs": list})
	case http.MethodPost:
		var in struct {
			Name string `json:"name"`
		}
		if !s.decodeJSON(w, r, &in) {
			return
		}
		org, _, err := s.orgs.CreateOrg(r.Context(), in.Name)
		if err != nil {
			s.orgsFailed(w, r, "create organisation", err)
			return
		}
		s.auditChange(r, "org.create", org.ID, "")
		util.WriteJSON(w, http.StatusCreated, org)
	default:
		methodNotAllowed(w, "GET, POST")
	}
}

func (s *Server) orgItem(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		org, err := s.orgs.GetOrg(r.Context(), id)
		if err != nil {
			s.orgsFailed(w, r, "get organisation", err)
			return
		}
		util.WriteJSON(w, http.StatusOK, org)
	case http.MethodPatch:
		var in orgs.Changes
		if !s.decodeJSON(w, r, &in) {
			return
		}
		org, err := s.orgs.UpdateOrg(r.Context(), id, in)
		if err != nil {
			s.orgsFailed(w, r, "update organisation", err)
			return
		}
		s.auditChange(r, "org.update", org.ID, org.Status)
		util.WriteJSON(w, http.StatusOK, org)
	default:
		methodNotAllowed(w, "GET, PATCH")
	}
}

func (s *Server) orgKeys(w http.ResponseWriter, r *http.Request, orgID string) {
	switch r.Method {
	case http.MethodGet:
		keys, err := s.orgs.ListKeys(r.Context(), orgID)
		if err != nil {
			s.orgsFailed(w, r, "list keys", err)
			return
		}
		util.WriteJSON(w, http.StatusOK, map[string]any{"keys": keys})
	case http.MethodPost:
		var in struct {
			Name string `json:"name"`
		}
		if !s.decodeJSON(w, r, &in) {
			return
		}
		key, secret, err := s.orgs.CreateKey(r.Context(), orgID, in.Name, actorOf(r))
		if err != nil {
			s.orgsFailed(w, r, "create key", err)
			return
		}
		s.auditChange(r, "org.key.create", orgID, key.ID)
		util.WriteJSON(w, http.StatusCreated, map[string]any{"id": key.ID, "prefix": key.Prefix, "name": key.Name, "key": secret})
	default:
		methodNotAllowed(w, "GET, POST")
	}
}

func (s *Server) orgsFailed(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, orgs.ErrNotFound):
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: orgs.ErrNotFound.Error()})
	case errors.Is(err, orgs.ErrInvalid):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
	case errors.Is(err, orgs.ErrHostedModeOff):
		util.WriteJSON(w, http.StatusConflict, util.ErrorResponse{Error: orgs.ErrHostedModeOff.Error()})
	default:
		s.logFor(r.Context()).Error(what+" failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
}
