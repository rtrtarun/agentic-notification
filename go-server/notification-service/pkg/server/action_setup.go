package server

import (
	"errors"
	"fmt"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

// minRetentionForActions is how long events must live for an action link to work for its whole
// seven days: a link whose event was purged answers "isn't valid".
const minRetentionForActions = actions.TokenTTL

// initActions wires the action link route (milestone 40b-3). Without ACTIONS_SIGNING_SECRET no
// token can be checked, so the route answers "isn't valid" to every link. It must run after the
// feedback, callbacks and delivery stores are built.
func (s *Server) initActions() error {
	pages, err := actions.NewPages()
	if err != nil {
		return fmt.Errorf("init action pages: %w", err)
	}
	s.actionPages = pages
	if s.cfg.ActionsPublicBaseURL == "" {
		s.logger.Info("ACTIONS_PUBLIC_BASE_URL is unset: messages carry no action links")
	}
	if s.cfg.ActionsSigningSecret == "" {
		return nil
	}
	codec, err := actions.NewCodec(s.cfg.ActionsSigningSecret)
	if err != nil {
		return fmt.Errorf("init action codec: %w", err)
	}
	events, ok := s.eventRepo.(actions.Events)
	if !ok {
		return errors.New("event repository cannot look up a recipient's events")
	}
	store, err := s.initActionStore()
	if err != nil {
		return err
	}
	s.actions = actions.NewService(codec, store, events, s.callbacks, s.cfg.ActionsCallbackSecret != "")
	if s.cfg.ActionsPublicBaseURL != "" {
		// Without a base URL no link can be made: messages go out as they always did.
		linker, err := actions.NewLinker(codec, s.cfg.ActionsPublicBaseURL)
		if err != nil {
			return fmt.Errorf("init action links: %w", err)
		}
		s.actionLinker = linker
		s.dispatcher.WithDecorator(actions.NewDecorator(linker, events))
	}
	if s.cfg.ActionsPublicBaseURL != "" && s.cfg.EventRetention > 0 && s.cfg.EventRetention < minRetentionForActions {
		s.logger.Warn("EVENT_RETENTION is shorter than the 7 days an action link lives: links to purged events will not work")
	}
	return nil
}

func (s *Server) initActionStore() (actions.Store, error) {
	if s.sqlDB != nil {
		return actions.NewPostgresStore(s.sqlDB), nil
	}
	fb, ok := s.feedbackStore.(feedback.TenantStore)
	if !ok {
		return nil, errors.New("feedback store has no tenant support")
	}
	return actions.NewMemoryStore(s.deliveryStore, fb), nil
}
