package pipeline

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/budget"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/preferences"
)

// ErrTenantEvent is returned by ProcessPending and ReleaseDelayed for an app (tenant) event.
// Those steps belong to the console workspace: a tenant event is decided once, at ingest, and
// never waits for the asynchronous worker.
var ErrTenantEvent = errors.New("tenant events are decided at ingest, not by the attention worker")

// ErrTenantsNotConfigured is returned by Handle for a tenant event when the pipeline was built
// without WithTenants.
var ErrTenantsNotConfigured = errors.New("tenant events are not enabled on this pipeline")

// Channels an app may ask for. Email, in_app and (with a Slack bot configured and a Slack user
// id on the contact) slack are delivered to app users; webhook is accepted so a request naming
// it is not refused, and held for the digest.
const (
	channelEmail   = delivery.ChannelEmail
	channelInApp   = "in_app"
	channelSlack   = "slack"
	channelWebhook = "webhook"
	channelDigest  = "digest"
)

// TenantRules reads the rules an app registered for its own tenant.
type TenantRules interface {
	List(ctx context.Context, tenantID string) ([]policy.TenantRule, error)
}

// TenantPreferences adjusts a non-critical tenant event with the recipient's quiet hours and
// mutes. It never answers for a critical event.
type TenantPreferences interface {
	DecideFor(ctx context.Context, tenantID, userID string, evt event.Event) (preferences.Adjustment, bool, error)
}

// TenantContacts reads a person's address at the moment it is needed.
type TenantContacts interface {
	Address(ctx context.Context, tenantID, userID, channel string) (string, error)
}

// TenantLinks adds the action links of a notification to the text of its email (milestone 40b-4).
// It is pure computation: no I/O, no lock, nothing that can wait. The pipeline still guards the
// call, because a critical event's inline email must go out whatever happens here.
type TenantLinks interface {
	Decorate(evt event.Event, body string) string
}

// TenantSlack sends a Slack direct message to a tenant person (milestone 40d-2). It is the
// delivery.Provider of the Slack bot, behind an interface so the pipeline never imports one.
type TenantSlack interface {
	Send(ctx context.Context, req notification.NotificationRequest) error
}

// TenantSlackLinks builds the link buttons of a notification for its Slack message. Like
// TenantLinks it is pure computation.
type TenantSlackLinks interface {
	ActionLinks(evt event.Event) []notification.ActionLink
}

// Tenants are the dependencies of tenant events. A nil field means "none": no rules, no
// preferences, no addresses.
type Tenants struct {
	Rules       TenantRules
	Preferences TenantPreferences
	Contacts    TenantContacts
	// EmailConfigured says an email provider is configured. Without one no email is queued or
	// sent, and the person gets in-app delivery only.
	EmailConfigured bool
	// Links, when set, adds action links to the body of a critical event's inline email. Queued
	// emails get theirs at send time from the dispatcher. Nil means no links.
	Links TenantLinks
	// Tuning is the snapshot of approved score adjustments the heuristic reads. Only the adjustments
	// keyed to the event's own tenant ever apply to a tenant event. Nil means none.
	Tuning *attention.Tuning
	// Slack, when set, delivers Slack direct messages to app users: queued for standard events
	// and best-effort inline for critical ones (see sendCriticalSlack). Nil means the slack
	// channel is not delivered. SlackLinks adds the buttons; nil means none.
	Slack      TenantSlack
	SlackLinks TenantSlackLinks
	// Now is the clock that stamps a tenant event's stored time; nil means time.Now. The stamp is
	// set before delivery so a link's token and the stored event agree on the time.
	Now func() time.Time
}

// WithTenants turns on tenant events (POST /v1/notify). Their layer 2 step uses the built-in
// heuristic only: a model configured with WithClassifier is never given a tenant event.
func (p *Pipeline) WithTenants(t Tenants) *Pipeline {
	p.tenants = &t
	p.tenantClassifier = attention.Guarded(attention.NewHeuristic().WithTuning(t.Tuning))
	return p
}

// handleTenant runs one app event through policy, dedup, the person's preferences, the
// person's budget and delivery. It is Handle for an event whose TenantID is not the default.
//
// A critical event is handled right after policy and dedup and nothing else touches it: no
// classifier, no preferences, no budget, no request or rule channels, no async worker, and no
// workspace targets. It is delivered inline to the person's own address.
func (p *Pipeline) handleTenant(ctx context.Context, evt event.Event) (event.Event, error) {
	if p.tenants == nil {
		return evt, ErrTenantsNotConfigured
	}
	stale, readErr := p.checkRedelivery(ctx, evt.ID)
	if isRefusal(readErr) {
		return evt, readErr
	}
	received := evt
	var err error
	// The stored time is fixed here, not by the store, so the tokens of action links made before
	// the event is saved (the inline email of a critical event) are the ones made after.
	evt.CreatedAt = p.tenantStoredTime(evt.CreatedAt)
	var tenantRules []policy.TenantRule
	if p.tenants.Rules != nil {
		// Failing here must not fall back to "no rules": a critical tenant rule could be missed.
		if tenantRules, err = p.tenants.Rules.List(ctx, evt.TenantID); err != nil {
			return evt, fmt.Errorf("read tenant rules: %w", err)
		}
	}

	_, policySpan := p.tracer.Start(ctx, "policy.Evaluate")
	evt, adaptive, bypass := p.applyTenantPolicy(evt, tenantRules)
	policySpan.End(nil)
	if err := p.afterFailedRead(evt, readErr); err != nil {
		return received, err
	}
	dedupCtx, dedupSpan := p.tracer.Start(ctx, "dedup.Check")
	duplicate := p.applyDedup(dedupCtx, &evt)
	dedupSpan.End(nil)

	if evt.AttentionClass == event.AttentionCritical {
		err = p.sendReserved(ctx, &evt, stale, func(ctx context.Context) error { return p.deliverTenantCritical(ctx, &evt) })
		if err != nil {
			return evt, err
		}
	} else {
		if duplicate {
			evt.DecisionState.Status = event.DecisionMerged
		} else if err := p.routeTenant(ctx, &evt, adaptive, bypass); err != nil {
			p.forgetDedup(evt)
			return evt, err
		}
		if err := p.eventRepo.Save(ctx, evt); err != nil {
			// Without this a retry of the same event would be merged as a duplicate and lost.
			p.forgetDedup(evt)
			return evt, fmt.Errorf("persist event: %w", err)
		}
	}
	if evt.AttentionClass == event.AttentionCritical {
		// Only now that the event is stored: a failed Save makes the app retry, and a retry must
		// not send a second Slack message (with buttons) for an event that was never stored.
		// The send never feeds back into the decision above.
		p.sendCriticalSlack(ctx, evt)
	}
	// Ids, titles, bodies and addresses never go in this line.
	p.logger.Debug("tenant event decided", "event_id", evt.ID, "attention_class", evt.AttentionClass, "decision_status", evt.DecisionState.Status)
	return evt, nil
}

// applyTenantPolicy classifies the event with the workspace's locked critical rules and then the
// tenant's own rules. It reports whether layer 2 may refine a standard result (an event no rule
// decides, or a rule that sets only channels) and whether the event must stay out of the digest.
// bypassDigest only lifts a background event to standard; it never makes one critical.
func (p *Pipeline) applyTenantPolicy(evt event.Event, rules []policy.TenantRule) (out event.Event, adaptive, bypass bool) {
	bypass = payloadBypassDigest(evt.Payload)
	decision, matched := p.policyEngine.EvaluateTenant(rules, evt)
	if matched {
		evt.AttentionClass = decision.AttentionClass
		evt.DecisionState = &event.DecisionState{Reason: decision.Reason, MatchedRule: decision.MatchedRule}
		evt.RouteChannels = decision.Channels
		adaptive, bypass = decision.Adaptive, bypass || decision.BypassDigest
	} else {
		evt.AttentionClass = event.AttentionStandard
		evt.DecisionState = &event.DecisionState{Reason: "no matching tenant rule, default standard"}
		adaptive = true
	}
	if bypass && evt.AttentionClass == event.AttentionBackground {
		evt.AttentionClass = event.AttentionStandard
		evt.DecisionState.Reason += "; bypassDigest keeps it out of the digest"
	}
	return evt, adaptive, bypass
}

// payloadBypassDigest reads the reserved payload key. appnotify refuses a non-boolean value.
func payloadBypassDigest(payload map[string]interface{}) bool {
	v, _ := payload["bypassDigest"].(bool)
	return v
}

// deliverTenantCritical sends a critical event at once to the one person it is for, by email,
// and marks it for their in-app feed. A person with no email address, or an instance with no
// email provider, gets in-app only. A send failure is returned so the caller forgets the dedup
// entry and stores nothing. The Slack direct message is not sent here: handleTenant starts it
// (best-effort, in the background) only after the event is stored, see sendCriticalSlack.
func (p *Pipeline) deliverTenantCritical(ctx context.Context, evt *event.Event) error {
	return p.deliverTenantCriticalEmail(ctx, evt)
}

// deliverTenantCriticalEmail is the inline email of a critical tenant event.
func (p *Pipeline) deliverTenantCriticalEmail(ctx context.Context, evt *event.Event) error {
	var addr string
	if p.tenants.Contacts != nil {
		var err error
		if addr, err = p.tenants.Contacts.Address(ctx, evt.TenantID, evt.RecipientID, channelEmail); err != nil {
			return fmt.Errorf("read recipient contact: %w", err)
		}
	}
	evt.InApp = true
	if addr == "" || !p.tenants.EmailConfigured {
		evt.DecisionState.Status = event.DecisionSent
		evt.DecisionState.Reason += "; in-app only: " + noEmailReason(addr != "")
		return nil
	}
	sctx, span := p.tracer.Start(ctx, "delivery.Send")
	err := p.deliverySvc.Send(sctx, notification.NotificationRequest{
		Agent:           notification.AgentInfo{Name: "attention-orchestration", Group: evt.Source},
		Title:           evt.Title,
		Message:         p.criticalBody(evt),
		EmailRecipients: []string{addr},
	})
	p.recorder.InlineDelivered(err == nil)
	if err != nil {
		// A provider error can quote the recipient's address, and this error reaches span logs.
		err = redactedError{msg: delivery.RedactError(err), cause: err}
	}
	span.End(err)
	p.logDirectMessage(ctx, evt, tenantMessage(*evt, delivery.ChannelEmail, time.Time{}), err)
	if err != nil {
		return fmt.Errorf("deliver critical event: %w", err)
	}
	evt.DecisionState.Status = event.DecisionSent
	evt.DecisionState.Reason += "; sent by email"
	return nil
}

// tenantStoredTime returns t, or the current time when t is zero, truncated to microseconds as
// both event stores keep it.
func (p *Pipeline) tenantStoredTime(t time.Time) time.Time {
	if t.IsZero() {
		now := time.Now
		if p.tenants.Now != nil {
			now = p.tenants.Now
		}
		t = now()
	}
	return t.UTC().Truncate(time.Microsecond)
}

// criticalBody is the body of a critical event's inline email: the app's body, plus its action
// links when configured. Making links must never fail, delay or gate the send, so a panic in the
// decorator (the one failure left for pure code) means the plain body goes out. Nothing about a
// link is logged.
func (p *Pipeline) criticalBody(evt *event.Event) (body string) {
	body = evt.Body
	if p.tenants.Links == nil {
		return body
	}
	defer func() {
		if recover() != nil {
			body = evt.Body
			p.logger.Warn("action links failed; sending the critical email without them", "event_id", evt.ID)
		}
	}()
	if decorated := p.tenants.Links.Decorate(*evt, evt.Body); decorated != "" {
		body = decorated
	}
	return body
}

// redactedError reads as its masked text (addresses and URLs removed) but still unwraps to the
// original, so errors.Is and errors.As keep working for callers.
type redactedError struct {
	msg   string
	cause error
}

func (e redactedError) Error() string { return e.msg }
func (e redactedError) Unwrap() error { return e.cause }

func noEmailReason(hasAddress bool) string {
	if hasAddress {
		return "no email provider is configured"
	}
	return "no email address on file"
}

// routeTenant decides what a non-critical tenant event does. The first row that applies wins:
//
//  1. background: held for the digest
//  2. only the digest channel allowed (or nothing): held
//  3. muted by the person: held
//  4. email possible and in quiet hours: delayed, the email waits for the window to end
//  5. email possible and the person's budget is used up: held (budget_exceeded)
//  6. email possible: queued now
//  7. no email or slack possible but in_app allowed: sent in-app only
//  8. otherwise (webhook only, or no way to email or message): held
//
// "Possible" channels are email (a provider and an address) and slack (a bot and a Slack user
// id); every possible channel the request and rule allow gets one queued job.
//
// In-app never counts against the budget and is not affected by mutes or quiet hours.
func (p *Pipeline) routeTenant(ctx context.Context, evt *event.Event, adaptive, bypass bool) error {
	if adaptive && !bypass && evt.AttentionClass == event.AttentionStandard {
		p.classifyTenant(ctx, evt)
	}
	allowed := allowedChannels(evt.RequestedChannels, evt.RouteChannels)
	evt.InApp = allowed[channelInApp]
	state := evt.DecisionState

	hold := func(status, why string) {
		state.Status = status
		state.Reason += "; " + why
	}
	if evt.AttentionClass == event.AttentionBackground {
		hold(event.DecisionDigest, "background, held for the digest")
		return nil
	}
	if !allowed[channelEmail] && !allowed[channelInApp] && !allowed[channelSlack] && !allowed[channelWebhook] {
		evt.InApp = false
		hold(event.DecisionDigest, "only the digest channel is allowed, held for the digest")
		return nil
	}

	var adj preferences.Adjustment
	var adjusted bool
	if p.tenants.Preferences != nil {
		var err error
		if adj, adjusted, err = p.tenants.Preferences.DecideFor(ctx, evt.TenantID, evt.RecipientID, *evt); err != nil {
			return fmt.Errorf("read tenant preferences: %w", err)
		}
	}
	// A mute holds the event even with bypassDigest: only a critical event overrides a mute.
	if adjusted && adj.Status == event.DecisionDigest {
		evt.AttentionClass = adj.AttentionClass
		hold(event.DecisionDigest, adj.Reason)
		return nil
	}

	var channels []string
	emailPossible, err := p.canEmail(ctx, evt, allowed)
	if err != nil {
		return err
	}
	if emailPossible {
		channels = append(channels, channelEmail)
	}
	slackPossible, err := p.canSlack(ctx, evt, allowed)
	if err != nil {
		return err
	}
	if slackPossible {
		channels = append(channels, channelSlack)
	}
	switch {
	case len(channels) > 0 && adjusted && adj.Status == event.DecisionDelayed:
		state.Status = event.DecisionDelayed
		state.Reason += "; " + adj.Reason
		return p.enqueueTenant(ctx, evt, adj.Until, channels)
	case len(channels) > 0 && p.tenantBudgetUsedUp(ctx, evt):
		return nil
	case len(channels) > 0:
		state.Status = event.DecisionQueued
		return p.enqueueTenant(ctx, evt, time.Time{}, channels)
	case allowed[channelInApp]:
		state.Status = event.DecisionSent
		state.Reason += "; in-app only"
		return nil
	}
	hold(event.DecisionDigest, "no way to deliver it: webhook is not delivered to app users, or there is no email or Slack address or provider; held")
	return nil
}

// canEmail reports whether an email can go to the person: email is allowed, a provider and the
// outbox are configured, and the person has an address now. The address is not kept.
func (p *Pipeline) canEmail(ctx context.Context, evt *event.Event, allowed map[string]bool) (bool, error) {
	if !allowed[channelEmail] || !p.tenants.EmailConfigured || p.outbox == nil || p.tenants.Contacts == nil {
		return false, nil
	}
	addr, err := p.tenants.Contacts.Address(ctx, evt.TenantID, evt.RecipientID, channelEmail)
	if err != nil {
		return false, fmt.Errorf("read recipient contact: %w", err)
	}
	return addr != "", nil
}

// canSlack reports whether a Slack direct message can go to the person: slack is allowed, the
// bot and the outbox are configured, and the person has a Slack user id now. The id is not kept.
func (p *Pipeline) canSlack(ctx context.Context, evt *event.Event, allowed map[string]bool) (bool, error) {
	if !allowed[channelSlack] || p.tenants.Slack == nil || p.outbox == nil || p.tenants.Contacts == nil {
		return false, nil
	}
	id, err := p.tenants.Contacts.Address(ctx, evt.TenantID, evt.RecipientID, channelSlack)
	if err != nil {
		return false, fmt.Errorf("read recipient contact: %w", err)
	}
	return id != "", nil
}

// tenantBudgetUsedUp counts one interruption against the person's own allowance and, when it is
// used up, marks the event budget_exceeded. A budget that fails lets the event through.
func (p *Pipeline) tenantBudgetUsedUp(ctx context.Context, evt *event.Event) bool {
	if p.budget == nil {
		return false
	}
	res, err := p.budget.Take(ctx, budget.TenantScope(evt.TenantID, evt.RecipientID))
	if err != nil {
		p.recorder.BudgetChecked(budgetUnavailable)
		p.logger.Warn("attention budget unavailable; letting the tenant event through", "event_id", evt.ID, "error", err)
		return false
	}
	if res.Allowed {
		p.recorder.BudgetChecked(budgetAllowed)
		return false
	}
	p.recorder.BudgetChecked(budgetExceeded)
	evt.DecisionState.Status = event.DecisionBudgetExceeded
	evt.DecisionState.Reason += fmt.Sprintf("; attention budget used (%d of %d interruptions this hour), held", res.Used, res.Limit)
	return true
}

// enqueueTenant queues one job per channel for the person, due at notBefore (now when it is zero
// or past). A failure is returned: a message that was promised must not be lost silently. A
// retry of the same event creates no second job for a channel that was already queued.
func (p *Pipeline) enqueueTenant(ctx context.Context, evt *event.Event, notBefore time.Time, channels []string) error {
	m := tenantMessage(*evt, channels[0], notBefore)
	m.Channels = channels
	if _, err := p.outbox.Enqueue(ctx, m); err != nil {
		return fmt.Errorf("queue tenant delivery: %w", err)
	}
	return nil
}

// tenantMessage is the delivery message of a tenant event: the app's own title and body, for
// exactly one channel and one person. The outbox never adds workspace routes or targets to it.
func tenantMessage(evt event.Event, channel string, notBefore time.Time) delivery.Message {
	return delivery.Message{
		EventID: evt.ID, Class: evt.AttentionClass, Group: evt.Source, Channels: []string{channel},
		Title: evt.Title, Body: evt.Body, TenantID: evt.TenantID, RecipientID: evt.RecipientID, NotBefore: notBefore,
	}
}

// classifyTenant lets the built-in heuristic move a standard event to background. It is never a
// configured model: until a tenant can opt in to AI, no tenant event is sent to one.
func (p *Pipeline) classifyTenant(ctx context.Context, evt *event.Event) {
	cctx, span := p.tracer.Start(ctx, "attention.Classify")
	c, err := p.tenantClassifier.Classify(cctx, *evt)
	span.End(err)
	if err != nil {
		p.logger.Warn("classification failed; keeping the rule's decision", "event_id", evt.ID, "error", err)
		return
	}
	evt.DecisionState.ModelVersion, evt.DecisionState.Confidence = c.Model, c.Confidence
	evt.DecisionState.Reason += "; attention " + c.Reason()
	if c.Class == event.AttentionBackground {
		evt.AttentionClass = event.AttentionBackground
	}
}

// allowedChannels is the request's channels (all five when it names none), narrowed by the
// matching rule's channels when it names any.
func allowedChannels(requested, rule []string) map[string]bool {
	base := requested
	if len(base) == 0 {
		base = []string{channelEmail, channelSlack, channelInApp, channelWebhook, channelDigest}
	}
	allowed := make(map[string]bool, len(base))
	for _, c := range base {
		allowed[c] = true
	}
	if len(rule) == 0 {
		return allowed
	}
	narrowed := make(map[string]bool, len(rule))
	for _, c := range rule {
		if allowed[c] {
			narrowed[c] = true
		}
	}
	return narrowed
}
