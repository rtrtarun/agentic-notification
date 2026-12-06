package server

import (
	"fmt"

	"github.com/agentpulse/notification-service/pkg/callbacks"
	"github.com/agentpulse/notification-service/pkg/delivery"
)

// initCallbacks builds the tenant callback service and, when ACTIONS_CALLBACK_SECRET is set,
// registers the signed sender on the dispatcher with its own attempt limit. Without the secret
// no callback is ever sent. It must run after the dispatcher is built.
func (s *Server) initCallbacks() error {
	policy := callbacks.Policy{
		AllowedHosts:  s.cfg.ActionsCallbackAllowedHosts,
		AllowInsecure: s.cfg.ActionsCallbackAllowInsecure,
	}
	store := s.initCallbackStore()
	s.callbacks = callbacks.NewService(store, policy)
	if policy.AllowInsecure {
		s.logger.Warn("ACTIONS_CALLBACK_ALLOW_INSECURE=true: callbacks may use http and private addresses; local development only")
	}
	if s.cfg.ActionsCallbackSecret == "" {
		return nil
	}
	signer, err := callbacks.NewSigner(s.cfg.ActionsCallbackSecret)
	if err != nil {
		return fmt.Errorf("init callback signer: %w", err)
	}
	sender := callbacks.NewSender(store, policy, signer, delivery.NewGuardedClient(!policy.AllowInsecure, callbacks.Timeout))
	s.dispatcher.
		WithJobSender(delivery.ChannelCallback, sender).
		WithMaxAttempts(delivery.ChannelCallback, callbacks.MaxAttempts).
		WithDeadLetterHook(s.callbackDeadLettered)
	if s.cfg.DispatcherDisabled {
		s.logger.Warn("ACTIONS_CALLBACK_SECRET is set but DISPATCHER_ENABLED=false: this process will not send callbacks")
	}
	return nil
}

func (s *Server) initCallbackStore() callbacks.Store {
	if s.sqlDB == nil {
		return callbacks.NewMemoryStore()
	}
	return callbacks.NewPostgresStore(s.sqlDB)
}

// callbackDeadLettered counts and logs a callback that will never be sent. It logs the tenant,
// the callback id and the attempts; never the URL, the body or a signature, and the error only
// after RedactError.
func (s *Server) callbackDeadLettered(j delivery.Job, cause error) {
	if j.Channel != delivery.ChannelCallback {
		return
	}
	s.metrics.CallbackDead()
	s.logger.Warn("callback dead-lettered", "tenant_id", j.TenantID, "callback_id", j.EventID,
		"attempts", j.Attempts, "error", delivery.RedactError(cause))
}
