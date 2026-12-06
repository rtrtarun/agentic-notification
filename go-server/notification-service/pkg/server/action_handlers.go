package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/agentpulse/notification-service/pkg/actions"
)

const (
	// actionsContentSecurityPolicy lets the page style itself and post back to itself, and
	// nothing else: no scripts, no external resources, no framing.
	actionsContentSecurityPolicy = "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'"
	actionsAllow                 = "GET, POST"
)

// actionsHandler serves GET and POST /v1/actions/{token}. There is no API key: the person who
// clicks has none, and the token is the authority. GET shows a confirmation page and changes
// nothing; POST acts once. The token is never logged, put in an error or used as a label: the
// route is always named /v1/actions/{token}, and the handler logs nothing about the request.
func (s *Server) actionsHandler(w http.ResponseWriter, r *http.Request) {
	setActionHeaders(w)
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", actionsAllow)
		s.writeActionPage(w, http.StatusMethodNotAllowed, actions.Page{Heading: "This method isn't allowed", Message: "Open the link in a browser."})
		return
	}
	token := strings.TrimPrefix(r.URL.Path, v1ActionsPrefix)
	if s.actions == nil || strings.Contains(token, "/") {
		s.writeActionPage(w, http.StatusNotFound, actions.InvalidPage())
		return
	}
	if r.Method == http.MethodGet {
		s.actionConfirm(w, r, token)
		return
	}
	s.actionAct(w, r, token)
}

func (s *Server) actionConfirm(w http.ResponseWriter, r *http.Request, token string) {
	preview, err := s.actions.Inspect(r.Context(), token)
	if err != nil {
		s.actionFailed(w, r, err)
		return
	}
	if preview.Done {
		s.writeActionPage(w, http.StatusOK, actions.AlreadyDonePage(""))
		return
	}
	s.writeActionPage(w, http.StatusOK, actions.ConfirmPage(preview.Label, preview.Title, s.actions.CSRF(token)))
}

func (s *Server) actionAct(w http.ResponseWriter, r *http.Request, token string) {
	if err := s.actions.Validate(token); err != nil {
		s.actionFailed(w, r, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, actions.MaxFormBytes)
	if err := r.ParseForm(); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.writeActionPage(w, http.StatusRequestEntityTooLarge, actions.TooLargePage())
			return
		}
		s.writeActionPage(w, http.StatusBadRequest, actions.BadRequestPage())
		return
	}
	res, err := s.actions.Act(r.Context(), token, r.PostForm.Get(actions.FormField))
	if err != nil {
		s.actionFailed(w, r, err)
		return
	}
	if res.AlreadyDone {
		s.writeActionPage(w, http.StatusOK, actions.AlreadyDonePage(res.ViewURL))
		return
	}
	s.writeActionPage(w, http.StatusOK, actions.DonePage(res.Label, res.ViewURL))
}

// actionFailed maps a service error to its page. Only a store failure is logged, and what is
// logged is the error's own fixed text: services wrap store errors with what failed and never
// with the token, a claim, the csrf value or the token hash.
func (s *Server) actionFailed(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, actions.ErrInvalid):
		s.writeActionPage(w, http.StatusNotFound, actions.InvalidPage())
	case errors.Is(err, actions.ErrExpired):
		s.writeActionPage(w, http.StatusGone, actions.ExpiredPage())
	case errors.Is(err, actions.ErrForbidden):
		s.writeActionPage(w, http.StatusForbidden, actions.ForbiddenPage())
	case errors.Is(err, actions.ErrNotReady):
		s.writeActionPage(w, http.StatusServiceUnavailable, actions.UnavailablePage())
	default:
		s.logFor(r.Context()).Error("action request failed", "error", err)
		s.writeActionPage(w, http.StatusInternalServerError, actions.FailedPage())
	}
}

// setActionHeaders sets the headers every action answer carries: nothing cached, no referrer (the
// URL holds the token), no sniffing, no framing.
func setActionHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", actionsContentSecurityPolicy)
}

func (s *Server) writeActionPage(w http.ResponseWriter, status int, page actions.Page) {
	body, err := s.actionPages.Render(page)
	if err != nil {
		http.Error(w, "Something went wrong", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(body) //nolint:gosec // G705: body is rendered by html/template, which escapes every value (pkg/actions/pages.go)
}
