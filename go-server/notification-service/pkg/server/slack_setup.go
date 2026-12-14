package server

import (
	"fmt"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/delivery"
)

// initSlackBot wires Slack direct messages for app users (milestone 40d-2). Without
// SLACK_BOT_TOKEN the channel is off: tenant Slack jobs are never queued, a critical event gets
// no Slack message, and the service says so once at start. The bot is a delivery provider on the
// dispatcher for tenant jobs only; the workspace's Slack webhook is untouched, and tenant Slack
// messages are not listed in /api/channels. It must run after initActions and the dispatcher.
func (s *Server) initSlackBot() error {
	if s.cfg.SlackBotToken == "" {
		s.logger.Info("SLACK_BOT_TOKEN is unset: Slack direct messages to app users are disabled")
		return nil
	}
	bot, err := delivery.NewSlackBotProvider(s.cfg.SlackBotToken, s.cfg.SlackAPIURL)
	if err != nil {
		return fmt.Errorf("init slack bot: %w", err)
	}
	var links delivery.ActionLinker
	if s.actionLinker != nil {
		if events, ok := s.eventRepo.(actions.Events); ok {
			links = actions.NewDecorator(s.actionLinker, events)
		}
	}
	s.slackBot = bot
	s.dispatcher.WithTenantSlack(bot, links)
	return nil
}
