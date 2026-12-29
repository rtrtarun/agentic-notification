package server

import (
	"net/http"
	"strings"

	"github.com/agentpulse/notification-service/pkg/orgs"
	"github.com/agentpulse/notification-service/pkg/util"
)

// workspaceKeysPath is where the owner of a hosted workspace manages its keys (milestone 50,
// MVP step 4). An agent sends events with such a key.
const workspaceKeysPath = workspacePath + "/keys"

// maxWorkspaceKeys is the most active keys that the owner can have at one time. An operator
// is not limited (/api/orgs/{id}/keys).
const maxWorkspaceKeys = 10

const errOnlyWorkspaceOwner = "only the signed-in owner of a hosted workspace manages its keys"

// workspaceKeysHandler lets the signed-in owner of a hosted workspace manage the keys of the
// workspace, and no other keys. A key never makes or revokes a key.
//
//	GET    /api/workspace/keys          the keys, with no secrets
//	POST   /api/workspace/keys          make a key; the key is in the answer one time
//	DELETE /api/workspace/keys/{keyId}  revoke a key
func (s *Server) workspaceKeysHandler(w http.ResponseWriter, r *http.Request) {
	p, _ := principalFrom(r.Context())
	if p.workspace == nil || p.workspace.keyID != "" || p.workspace.role != orgs.RoleOwner {
		util.WriteJSON(w, http.StatusForbidden, util.ErrorResponse{Error: errOnlyWorkspaceOwner})
		return
	}
	orgID := p.workspace.orgID
	rest := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, workspaceKeysPath), "/")
	switch {
	case rest == "" && r.Method == http.MethodGet:
		keys, err := s.orgs.ListKeys(r.Context(), orgID)
		if err != nil {
			s.orgsFailed(w, r, "list workspace keys", err)
			return
		}
		util.WriteJSON(w, http.StatusOK, map[string]any{"keys": keys})
	case rest == "" && r.Method == http.MethodPost:
		s.createWorkspaceKey(w, r, orgID)
	case rest == "":
		methodNotAllowed(w, "GET, POST")
	case strings.Contains(rest, "/"):
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: orgs.ErrNotFound.Error()})
	case r.Method != http.MethodDelete:
		methodNotAllowed(w, http.MethodDelete)
	default:
		// RevokeKey refuses a key of another organisation with ErrNotFound.
		if err := s.orgs.RevokeKey(r.Context(), orgID, rest); err != nil {
			s.orgsFailed(w, r, "revoke workspace key", err)
			return
		}
		s.auditChange(r, "workspace.key.revoke", orgID, rest)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) createWorkspaceKey(w http.ResponseWriter, r *http.Request, orgID string) {
	var in struct {
		Name string `json:"name"`
	}
	if !s.decodeJSON(w, r, &in) {
		return
	}
	keys, err := s.orgs.ListKeys(r.Context(), orgID)
	if err != nil {
		s.orgsFailed(w, r, "list workspace keys", err)
		return
	}
	active := 0
	for _, k := range keys {
		if k.RevokedAt == nil {
			active++
		}
	}
	if active >= maxWorkspaceKeys {
		util.WriteJSON(w, http.StatusConflict, util.ErrorResponse{Error: "a workspace can have at most 10 active keys; revoke one first"})
		return
	}
	key, secret, err := s.orgs.CreateKey(r.Context(), orgID, in.Name, actorOf(r))
	if err != nil {
		s.orgsFailed(w, r, "create workspace key", err)
		return
	}
	s.auditChange(r, "workspace.key.create", orgID, key.ID)
	util.WriteJSON(w, http.StatusCreated, map[string]any{"id": key.ID, "prefix": key.Prefix, "name": key.Name, "key": secret})
}
