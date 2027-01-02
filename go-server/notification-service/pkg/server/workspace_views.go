package server

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/inbox"
	"github.com/agentpulse/notification-service/pkg/insights"
)

// workspaceViews are the console reads of one hosted workspace (milestone 50d). Each one reads
// only the events of the workspace's tenant. serveWorkspace builds them for each request.
type workspaceViews struct {
	events   event.Repository
	inbox    *inbox.Service
	insights *insights.Service
}

// errNoWorkspaceViews is the error when the event store cannot give a view for each workspace.
var errNoWorkspaceViews = errors.New("the event store has no workspace views")

// workspaceViewsFor builds the reads of workspace tenantID over the stores of the deployment.
func (s *Server) workspaceViewsFor(tenantID string) (*workspaceViews, error) {
	if s.inboxState == nil {
		return nil, errNoWorkspaceViews
	}
	var (
		events event.Repository
		store  inbox.Store
		state  inbox.Repository
		stats  insights.Store
	)
	switch repo := s.eventRepo.(type) {
	case *event.InMemoryRepository:
		view, err := repo.ForTenant(tenantID)
		if err != nil {
			return nil, err
		}
		events, state = view, s.inboxState
		memStore := inbox.NewMemoryStore(view, state)
		store, stats = memStore, insights.NewMemoryStore(memStore)
	case *event.PostgresRepository:
		view, err := repo.ForTenant(tenantID)
		if err != nil {
			return nil, err
		}
		pgState, ok := s.inboxState.(*inbox.PostgresRepository)
		if !ok {
			return nil, errNoWorkspaceViews
		}
		scopedState, err := pgState.ForTenant(tenantID)
		if err != nil {
			return nil, err
		}
		scopedStore, err := inbox.NewPostgresStore(s.sqlDB).ForTenant(tenantID)
		if err != nil {
			return nil, err
		}
		scopedStats, err := insights.NewPostgresStore(s.sqlDB).ForTenant(tenantID)
		if err != nil {
			return nil, err
		}
		events, state, store, stats = view, scopedState, scopedStore, scopedStats
	default:
		return nil, errNoWorkspaceViews
	}
	box := inbox.NewService(events, state, store)
	return &workspaceViews{events: events, inbox: box, insights: insights.NewService(stats, box)}, nil
}

// viewsOf returns the workspace views of the caller, or nil for every principal that is not a
// hosted workspace.
func viewsOf(ctx context.Context) *workspaceViews {
	if p, ok := principalFrom(ctx); ok && p.workspace != nil {
		return p.workspace.views
	}
	return nil
}

// eventsFor returns the events that the caller may read.
func (s *Server) eventsFor(ctx context.Context) event.Repository {
	if v := viewsOf(ctx); v != nil {
		return v.events
	}
	return s.eventRepo
}

// inboxFor returns the inbox that the caller may read.
func (s *Server) inboxFor(ctx context.Context) *inbox.Service {
	if v := viewsOf(ctx); v != nil {
		return v.inbox
	}
	return s.inbox
}

// insightsFor returns the analytics that the caller may read.
func (s *Server) insightsFor(ctx context.Context) *insights.Service {
	if v := viewsOf(ctx); v != nil {
		return v.insights
	}
	return s.insights
}

// workspaceReadPaths are the console reads that a hosted workspace may use. Each one answers
// from workspaceViews. A path that ends in "/" allows exactly one more path segment.
var workspaceReadPaths = []string{
	workspacePath,
	"/events",
	apiEventsPath,
	tracesPrefix,
	tracesPrefix + "/",
	"/api/notifications",
	"/api/notifications/",
	"/api/analytics",
}

// workspaceActions are the inbox actions on one notification (POST /api/notifications/{id}/...).
var workspaceActions = map[string]bool{"acknowledge": true, "resolve": true, "snooze": true}

// workspaceRoute reports whether a hosted workspace may use this method and path: the reads of
// workspaceReadPaths, and the writes of workspaceWrite (milestone 50, MVP step 4).
func workspaceRoute(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead {
		return workspaceWrite(method, path)
	}
	for _, allowed := range workspaceReadPaths {
		if !strings.HasSuffix(allowed, "/") {
			if path == allowed {
				return true
			}
			continue
		}
		if rest, ok := strings.CutPrefix(path, allowed); ok && rest != "" && !strings.Contains(rest, "/") {
			return true
		}
	}
	return false
}

// workspaceWrite reports whether a hosted workspace may send this write: a new event
// (POST /api/events) and the inbox actions. Each one goes to the stores of the workspace only.
func workspaceWrite(method, path string) bool {
	if method == http.MethodPost && path == apiEventsPath {
		return true
	}
	rest, ok := strings.CutPrefix(path, inboxPrefix+"/")
	if !ok || rest == "" {
		return false
	}
	id, action, nested := strings.Cut(rest, "/")
	switch {
	case id == "":
		return false
	case !nested && method == http.MethodPost:
		return id == "mark-all-read" || id == "bulk-actions"
	case !nested:
		return method == http.MethodPatch || method == http.MethodDelete
	}
	return method == http.MethodPost && workspaceActions[action]
}

// workspaceSessionRoute reports whether a signed-in person of a hosted workspace may use this
// method and path: the routes of workspaceRoute, the routes of the person's own session, and
// the keys of the workspace. A key of the workspace never reaches the keys.
func workspaceSessionRoute(method, path string) bool {
	switch {
	case workspaceRoute(method, path):
		return true
	case method == http.MethodGet || method == http.MethodHead:
		return path == authPrefix+"/me" || path == workspaceKeysPath
	case method == http.MethodPost:
		return path == authPrefix+"/logout" || path == authPrefix+"/password" || path == workspaceKeysPath
	case method == http.MethodDelete:
		id, ok := strings.CutPrefix(path, workspaceKeysPath+"/")
		return ok && id != "" && !strings.Contains(id, "/")
	}
	return false
}
