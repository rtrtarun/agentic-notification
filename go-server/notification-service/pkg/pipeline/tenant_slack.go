package pipeline

import (
	"context"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
)

const (
	// criticalSlackTimeout bounds the background Slack send of a critical tenant event.
	criticalSlackTimeout = 10 * time.Second
	// criticalSlackRecordTimeout bounds writing the delivery-log row of that send. It runs on its
	// own context, so a Slack call that used up its whole timeout still leaves its failure record.
	criticalSlackRecordTimeout = 5 * time.Second
	// maxCriticalSlackSends caps the background Slack sends in flight at once. When Slack hangs, a
	// burst of critical events must not pile up goroutines: the extra messages are skipped (the
	// inline email still goes out).
	maxCriticalSlackSends = 16
)

// sendCriticalSlack direct-messages a critical tenant event to the person on Slack, when a bot is
// configured and they have a Slack user id. handleTenant calls it only after the event is stored.
// It is best-effort by design (the sacred invariant): it runs after the inline email path has
// finished, on its own goroutine with its own timeout and no link to the request, so a slow,
// failing or blocked Slack API can never delay, block or fail the email, and never delays the
// answer to the app. A failure is logged redacted and recorded in the delivery log as a dead
// direct delivery; it is never returned and never queued. When maxCriticalSlackSends are already
// in flight the message is skipped and only a count is logged. The critical event never reaches
// AI, dedup merging, preferences or budgets on this path.
func (p *Pipeline) sendCriticalSlack(ctx context.Context, evt event.Event) {
	if p.tenants.Slack == nil || p.tenants.Contacts == nil {
		return
	}
	if n := p.slackInFlight.Add(1); n > maxCriticalSlackSends {
		p.slackInFlight.Add(-1)
		p.logger.Warn("critical slack skipped: too many sends in flight; the email is unaffected", "in_flight", n-1, "limit", maxCriticalSlackSends)
		return
	}
	// The buttons are pure computation, made here so the goroutine holds plain values only.
	req := notification.NotificationRequest{
		Agent: notification.AgentInfo{Name: "attention-orchestration", Group: evt.Source},
		Title: evt.Title, Message: evt.Body, Actions: p.criticalSlackActions(&evt),
	}
	timeout := p.slackTimeout
	if timeout <= 0 {
		timeout = criticalSlackTimeout
	}
	bg := context.WithoutCancel(ctx)
	go func() {
		defer p.slackInFlight.Add(-1)
		defer func() {
			if recover() != nil {
				p.logger.Warn("critical slack send panicked; the email path is unaffected", "event_id", evt.ID)
			}
		}()
		sctx, cancel := context.WithTimeout(bg, timeout)
		defer cancel()
		id, err := p.tenants.Contacts.Address(sctx, evt.TenantID, evt.RecipientID, channelSlack)
		if err != nil {
			// A message that could not be addressed is a failed delivery, not a skipped one.
			p.recorder.InlineDelivered(false)
			p.logger.Warn("critical slack skipped: contact unavailable", "event_id", evt.ID, "error", delivery.RedactError(err))
			return
		}
		if id == "" {
			return
		}
		req.SlackUserIDs = []string{id}
		err = p.tenants.Slack.Send(sctx, req)
		p.recorder.InlineDelivered(err == nil)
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

// slackPollInterval is how often a drain checks the sends in flight.
const slackPollInterval = 5 * time.Millisecond

// WaitBackground blocks until the background Slack sends of critical tenant events have finished.
// Each is bounded by criticalSlackTimeout; this is for tests.
func (p *Pipeline) WaitBackground() { p.WaitBackgroundFor(2 * criticalSlackTimeout) }

// WaitBackgroundFor is WaitBackground for a graceful shutdown: it gives up after timeout and
// returns how many sends were still in flight (0 when all finished). It polls the in-flight
// count, so it is safe to call while new sends may still start.
func (p *Pipeline) WaitBackgroundFor(timeout time.Duration) int {
	deadline := time.Now().Add(timeout)
	for {
		n := int(p.slackInFlight.Load())
		if n == 0 || !time.Now().Before(deadline) {
			return n
		}
		time.Sleep(slackPollInterval)
	}
}

// recordCriticalSlack logs the direct message in the delivery log under the slack channel, so a
// failure is visible next to queued ones. Its own failure is only logged. It writes with a fresh
// short context (values kept, cancellation and deadline of the Slack call dropped): a Slack call
// that timed out must still leave its failure record.
func (p *Pipeline) recordCriticalSlack(ctx context.Context, evt event.Event, sendErr error) {
	if p.outbox == nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), criticalSlackRecordTimeout)
	defer cancel()
	if err := p.outbox.RecordDirect(rctx, tenantMessage(evt, channelSlack, time.Time{}), channelSlack, sendErr); err != nil {
		p.logger.Warn("log critical slack delivery failed", "event_id", evt.ID, "error", delivery.RedactError(err))
	}
}
