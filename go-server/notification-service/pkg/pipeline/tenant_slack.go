package pipeline

import (
	"context"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
)

// criticalSlackTimeout bounds the background Slack send of a critical tenant event.
const criticalSlackTimeout = 10 * time.Second

// sendCriticalSlack direct-messages a critical tenant event to the person on Slack, when a bot is
// configured and they have a Slack user id. It is best-effort by design (the sacred invariant):
// it runs after the inline email path has finished, on its own goroutine with its own timeout and
// no link to the request, so a slow, failing or blocked Slack API can never delay, block or fail
// the email, and never delays the answer to the app. A failure is logged redacted and recorded
// in the delivery log as a dead direct delivery; it is never returned and never queued. The
// critical event never reaches AI, dedup merging, preferences or budgets on this path.
func (p *Pipeline) sendCriticalSlack(ctx context.Context, evt event.Event) {
	if p.tenants.Slack == nil || p.tenants.Contacts == nil {
		return
	}
	// The buttons are pure computation, made here so the goroutine holds plain values only.
	req := notification.NotificationRequest{
		Agent: notification.AgentInfo{Name: "attention-orchestration", Group: evt.Source},
		Title: evt.Title, Message: evt.Body, Actions: p.criticalSlackActions(&evt),
	}
	bg := context.WithoutCancel(ctx)
	p.background.Add(1)
	go func() {
		defer p.background.Done()
		defer func() {
			if recover() != nil {
				p.logger.Warn("critical slack send panicked; the email path is unaffected", "event_id", evt.ID)
			}
		}()
		bg, cancel := context.WithTimeout(bg, criticalSlackTimeout)
		defer cancel()
		id, err := p.tenants.Contacts.Address(bg, evt.TenantID, evt.RecipientID, channelSlack)
		if err != nil {
			p.logger.Warn("critical slack skipped: contact unavailable", "event_id", evt.ID, "error", delivery.RedactError(err))
			return
		}
		if id == "" {
			return
		}
		req.SlackUserIDs = []string{id}
		err = p.tenants.Slack.Send(bg, req)
		if err != nil {
			// Provider errors are already free of the token and the user id; redact anyway.
			p.logger.Warn("critical slack direct message failed", "event_id", evt.ID, "error", delivery.RedactError(err))
		}
		p.recordCriticalSlack(bg, evt, err)
	}()
}

// criticalSlackActions makes the buttons of a critical event's Slack message. Like criticalBody
// it must never fail the send: a panic in the links code means a message without buttons.
func (p *Pipeline) criticalSlackActions(evt *event.Event) (actions []notification.ActionLink) {
	if p.tenants.SlackLinks == nil {
		return nil
	}
	defer func() {
		if recover() != nil {
			actions = nil
			p.logger.Warn("action links failed; sending the critical slack message without them", "event_id", evt.ID)
		}
	}()
	return p.tenants.SlackLinks.ActionLinks(*evt)
}

// WaitBackground blocks until the background Slack sends of critical tenant events have finished.
// Each is bounded by criticalSlackTimeout; this is for tests and a graceful shutdown.
func (p *Pipeline) WaitBackground() { p.background.Wait() }

// recordCriticalSlack logs the direct message in the delivery log under the slack channel, so a
// failure is visible next to queued ones. Its own failure is only logged.
func (p *Pipeline) recordCriticalSlack(ctx context.Context, evt event.Event, sendErr error) {
	if p.outbox == nil {
		return
	}
	if err := p.outbox.RecordDirect(ctx, tenantMessage(evt, channelSlack, time.Time{}), channelSlack, sendErr); err != nil {
		p.logger.Warn("log critical slack delivery failed", "event_id", evt.ID, "error", delivery.RedactError(err))
	}
}
