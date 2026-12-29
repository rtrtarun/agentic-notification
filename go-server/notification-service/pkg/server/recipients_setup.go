package server

import "github.com/agentpulse/notification-service/pkg/recipients"

// initRecipients connects the resolver and the personal delivery views. The dispatcher reads each
// address from this resolver. Call it after initAuth, initSlackBot and the creation of the dispatcher.
func (s *Server) initRecipients() {
	resolver := recipients.NewResolver(s.accounts, s.contacts).
		RequireVerifiedEmail(s.cfg.AuthEmailVerification == emailVerificationRequired)
	if lookup, ok := s.slackBot.(recipients.SlackLookup); ok {
		resolver.WithSlack(lookup, nil)
	}
	s.dispatcher.WithRecipients(resolver)
	s.personal = recipients.NewPersonal(resolver, s.deliveryStore, recipients.Settings{
		Enabled:       s.cfg.PersonalDelivery,
		DispatcherOff: s.cfg.DispatcherDisabled,
		Email:         emailProvider(s.cfg) != nil,
		Slack:         s.slackBot != nil,
	})
}
