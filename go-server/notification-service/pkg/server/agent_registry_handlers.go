package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/agentpulse/notification-service/pkg/agents"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/util"
)

const agentsPrefix = "/api/agents"

// agentsHandler routes the agent registry (milestone 50b). The console workspace only.
//
//	GET    /api/agents          registered and discovered agents
//	GET    /api/agents/{name}   one agent
//	PUT    /api/agents/{name}   register or change (admin)
//	DELETE /api/agents/{name}   remove the registration (admin)
//
// A name can contain "/", so all the text after the prefix is the name.
func (s *Server) agentsHandler(w http.ResponseWriter, r *http.Request) {
	name, item := strings.CutPrefix(r.URL.Path, agentsPrefix+"/")
	if !item || name == "" {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		list, err := s.agents.List(r.Context(), event.DefaultTenant)
		if err != nil {
			s.agentsFailed(w, r, "list agents", err)
			return
		}
		util.WriteJSON(w, http.StatusOK, map[string]any{"agents": list})
		return
	}
	switch r.Method {
	case http.MethodGet:
		agent, err := s.agents.Get(r.Context(), event.DefaultTenant, name)
		if err != nil {
			s.agentsFailed(w, r, "get agent", err)
			return
		}
		util.WriteJSON(w, http.StatusOK, agent)
	case http.MethodPut:
		s.putAgent(w, r, name)
	case http.MethodDelete:
		if !s.requireAdmin(w, r) {
			return
		}
		if err := s.agents.Delete(r.Context(), event.DefaultTenant, name); err != nil {
			s.agentsFailed(w, r, "delete agent", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		methodNotAllowed(w, "GET, PUT, DELETE")
	}
}

func (s *Server) putAgent(w http.ResponseWriter, r *http.Request, name string) {
	if !s.requireAdmin(w, r) {
		return
	}
	var in agents.Changes
	if !s.decodeJSON(w, r, &in) {
		return
	}
	agent, created, err := s.agents.Register(r.Context(), event.DefaultTenant, name, in, actorOf(r))
	if err != nil {
		s.agentsFailed(w, r, "register agent", err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	util.WriteJSON(w, status, agent)
}

func (s *Server) agentsFailed(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, agents.ErrNotFound):
		util.WriteJSON(w, http.StatusNotFound, util.ErrorResponse{Error: agents.ErrNotFound.Error()})
	case errors.Is(err, agents.ErrInvalid):
		util.WriteJSON(w, http.StatusBadRequest, util.ErrorResponse{Error: err.Error()})
	default:
		s.logFor(r.Context()).Error(what+" failed", "error", err)
		util.WriteJSON(w, http.StatusInternalServerError, util.ErrorResponse{Error: errInternal})
	}
}
