package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/budget"
	"github.com/agentpulse/notification-service/pkg/dedup"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/overrides"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/preferences"
	"github.com/agentpulse/notification-service/pkg/stream"
	"github.com/agentpulse/notification-service/pkg/telemetry"
)

// ErrDuplicateDelivery means an event with the same ID was already processed,
// typically a webhook redelivery. The caller should acknowledge it without
// delivering anything again.
var ErrDuplicateDelivery = errors.New("event already processed")

// ErrDeliveryInProgress means another request is sending this event right now. The caller must
// ask the sender to retry, never report the event as done: the other send may still fail.
var ErrDeliveryInProgress = errors.New("event is being delivered; retry shortly")

// forgetTimeout bounds the cleanup that runs after a failed delivery or save, and the writes
// that finish a reservation.
const forgetTimeout = 2 * time.Second

// criticalDeliveryTimeout bounds the inline delivery of a critical event, which does not follow
// the caller's cancellation. Novu and all its recipients share 45 seconds, and the
// FallbackProvider keeps the last 15 seconds (delivery.SMTPReserve) for SMTP, which has no timeout
// of its own. It also covers one webhook, Slack or SMS call, and it stays well inside criticalLease.
const criticalDeliveryTimeout = 60 * time.Second

// criticalLease is how long a reservation of a critical event holds. It is longer than the
// reservation, the delivery and the writes after it together, so a live send is never taken over; after a crash, the first retry once it has
// passed sends the alert.
const criticalLease = 2 * time.Minute

// reserveTimeout bounds Reserve (see boundedCall), which does not follow the request's cancellation: a reservation
// written but reported as cancelled would hold an unsent alert for the whole lease.
const reserveTimeout = 5 * time.Second

// lookupTimeout bounds the duplicate read before the reservation, well inside the request timeout,
// so a database that does not answer cannot hold back a critical event for the whole request. The
// Java service uses the same limit.
const lookupTimeout = 5 * time.Second

// criticalDedupTimeout bounds the dedup check of a critical event, which runs before its inline
// send. A healthy Redis answers in a few milliseconds, so 250 ms also covers a new connection or a
// short pause, and it is a delay that no person notices. After it, the event is treated as unique.
const criticalDedupTimeout = 250 * time.Millisecond

// Reserver makes sure one critical event is sent by one request at a time: the event is
// stored as "sending" before delivery and completed or released after it.
type Reserver interface {
	// Lookup says whether the id is unknown, done, being sent, or left by a send whose lease passed.
	Lookup(ctx context.Context, id string) (event.ReservationState, error)
	// Reserve atomically stores evt as "sending" for lease, taking over a stale reservation. It
	// returns event.ErrReservationDone or event.ErrReservationHeld when it may not.
	Reserve(ctx context.Context, evt event.Event, lease time.Duration) error
	// Complete stores the final decision of a reserved event.
	Complete(ctx context.Context, evt event.Event) error
	// Release removes the reservation of an event that was not sent.
	Release(ctx context.Context, evt event.Event) error
}

// EventStore is the event persistence the pipeline needs.
type EventStore interface {
	event.Repository
	Reserver
}

// Config holds the default channels used for critical events.
type Config struct {
	DefaultEmailRecipients []string
	SlackWebhookURLs       []string
	TeamsWebhookURLs       []string
	SMSRecipients          []string
}

// Preferences adjusts non-critical events (quiet hours, muted sources). It is
// consulted only for events that are not critical.
type Preferences interface {
	Decide(evt event.Event) (preferences.Adjustment, bool)
}

// Overrides holds the always and never notify choices people made from feedback.
// They outrank preferences and never answer for a critical event.
type Overrides interface {
	Decide(evt event.Event) (overrides.Decision, bool)
}

// Outbox queues non-critical deliveries and logs critical ones. It is a plain
// routing table plus a queue; nothing in it decides by model.
type Outbox interface {
	Enqueue(ctx context.Context, m delivery.Message) (int, error)
	// Routed reports whether the class has a configured channel to be sent to.
	Routed(class string) bool
	// RoutedFor is Routed taking a rule's channel override into account.
	RoutedFor(class string, override []string) bool
	RecordDirect(ctx context.Context, m delivery.Message, channels string, sendErr error) error
}

// Publisher is told when an event has been processed, so connected consoles can refresh.
type Publisher interface {
	Publish(m stream.Message)
}

// Recorder is told what the pipeline decided, for metrics. It only observes: nothing reads it
// to decide, and its methods must not block or do I/O. *metrics.Registry implements it.
type Recorder interface {
	// Decided reports a decision returned at ingest: the attention class and decision status.
	Decided(class, status string)
	// BudgetChecked reports a consultation of the attention budget: allowed, exceeded or
	// unavailable. It is never called for a critical event.
	BudgetChecked(result string)
	// InlineDelivered reports how an inline delivery of a critical event ended.
	InlineDelivered(ok bool)
}

// Results of a budget consultation, as given to Recorder.BudgetChecked.
const (
	budgetAllowed     = "allowed"
	budgetExceeded    = "exceeded"
	budgetUnavailable = "unavailable"
)

type noRecorder struct{}

func (noRecorder) Decided(string, string) {}
func (noRecorder) BudgetChecked(string)   {}
func (noRecorder) InlineDelivered(bool)   {}

type Pipeline struct {
	recorder     Recorder
	prefs        Preferences
	overrides    Overrides
	classifier   attention.Classifier
	outbox       Outbox
	publisher    Publisher
	policyEngine *policy.Engine
	deliverySvc  *delivery.Service
	eventRepo    EventStore
	cfg          Config
	deduper      dedup.Deduper
	budget       budget.Budget
	async        bool
	tenants      *Tenants
	// tenantClassifier is the built-in heuristic, the only classifier a tenant event ever meets.
	tenantClassifier attention.Classifier
	tracer           *telemetry.Tracer
	logger           *slog.Logger
	// slackInFlight counts the best-effort Slack sends of critical tenant events (tenant_slack.go), to cap and drain them; slackTimeout overrides their timeout in tests.
	slackInFlight atomic.Int64
	slackTimeout  time.Duration
	// criticalTimeout overrides criticalDeliveryTimeout in tests.
	criticalTimeout time.Duration
}

func New(
	engine *policy.Engine,
	deliverySvc *delivery.Service,
	eventRepo EventStore,
	cfg Config,
) *Pipeline {
	return &Pipeline{
		policyEngine: engine,
		deliverySvc:  deliverySvc,
		eventRepo:    eventRepo,
		cfg:          cfg,
		logger:       slog.Default(),
		recorder:     noRecorder{},
	}
}

// WithRecorder counts decisions, budget consultations and critical inline deliveries. A nil
// recorder is ignored.
func (p *Pipeline) WithRecorder(r Recorder) *Pipeline {
	if r != nil {
		p.recorder = r
	}
	return p
}

// WithLogger sets the logger used for non-fatal problems such as a dedup store outage.
func (p *Pipeline) WithLogger(l *slog.Logger) *Pipeline {
	if l != nil {
		p.logger = l
	}
	return p
}

// WithPreferences applies quiet hours and muted sources to non-critical events.
func (p *Pipeline) WithPreferences(pref Preferences) *Pipeline {
	p.prefs = pref
	return p
}

// WithClassifier lets Attention Intelligence refine non-critical events whose rule
// allows it. The classifier is wrapped so it can never see a critical event or
// escalate one. Without it, rules alone decide.
func (p *Pipeline) WithClassifier(c attention.Classifier) *Pipeline {
	p.classifier = attention.Guarded(c)
	return p
}

// WithOverrides applies always and never notify choices before quiet hours and mutes.
func (p *Pipeline) WithOverrides(o Overrides) *Pipeline {
	p.overrides = o
	return p
}

// WithOutbox sends standard and background events to the channels they are routed to,
// and logs each critical delivery.
func (p *Pipeline) WithOutbox(o Outbox) *Pipeline {
	p.outbox = o
	return p
}

// WithPublisher announces each processed event to live consoles.
func (p *Pipeline) WithPublisher(pub Publisher) *Pipeline {
	p.publisher = pub
	return p
}

// WithDeduper enables deduplication and threading for non-critical events.
func (p *Pipeline) WithDeduper(d dedup.Deduper) *Pipeline {
	p.deduper = d
	return p
}

// Handle runs one event through policy, dedup, delivery and persistence. It
// returns ErrDuplicateDelivery when the event ID was already processed.
func (p *Pipeline) Handle(ctx context.Context, evt event.Event) (event.Event, error) {
	// First, so rules, dedup, delivery and storage all see the same text (PostgreSQL refuses U+0000).
	// Event ids never derive from stripped text, so redelivery is recognised as before.
	evt = event.StripNUL(evt)
	ctx, span := p.tracer.Start(ctx, "pipeline.Handle")
	// Source and rule name are free text an app chooses: they stay off the spans of tenant events.
	tenantEvent := !evt.IsDefaultTenant()
	if !tenantEvent {
		span.SetAttribute(telemetry.AttrEventSource, evt.Source)
	}
	span.SetAttribute(telemetry.AttrEventType, evt.EventType)
	span.SetAttribute(telemetry.AttrAgentTraceID, evt.TraceID)
	out, err := p.handle(ctx, evt)
	// Only the decision's names go on the span: never the payload, the reason text or the error.
	span.SetAttribute(telemetry.AttrAttentionClass, out.AttentionClass)
	if out.DecisionState != nil {
		span.SetAttribute(telemetry.AttrDecisionStatus, out.DecisionState.Status)
		if !tenantEvent {
			span.SetAttribute(telemetry.AttrRuleName, out.DecisionState.MatchedRule)
		}
	}
	if errors.Is(err, ErrDuplicateDelivery) {
		span.End(nil)
		return out, ErrDuplicateDelivery
	}
	if errors.Is(err, ErrDeliveryInProgress) {
		span.End(nil)
		return out, ErrDeliveryInProgress
	}
	span.End(err)
	if err == nil {
		status := ""
		if out.DecisionState != nil {
			status = out.DecisionState.Status
		}
		p.recorder.Decided(out.AttentionClass, status)
	}
	return out, err
}

func (p *Pipeline) handle(ctx context.Context, evt event.Event) (event.Event, error) {
	if event.IsHostedTenant(evt.TenantID) {
		return p.handleHosted(ctx, evt)
	}
	if !evt.IsDefaultTenant() {
		return p.handleTenant(ctx, evt)
	}
	stale, readErr := p.checkRedelivery(ctx, evt.ID)
	if isRefusal(readErr) {
		return evt, readErr
	}

	received := evt
	_, policySpan := p.tracer.Start(ctx, "policy.Evaluate")
	evt, adaptive := p.applyPolicy(evt)
	policySpan.End(nil)
	// Before dedup: an event that is refused here must leave no dedup entry.
	if err := p.afterFailedRead(evt, readErr); err != nil {
		return received, err
	}
	dedupCtx, dedupSpan := p.tracer.Start(ctx, "dedup.Check")
	duplicate := p.applyDedup(dedupCtx, &evt)
	dedupSpan.End(nil)

	if evt.AttentionClass == event.AttentionCritical {
		err := p.sendReserved(ctx, &evt, stale, func(ctx context.Context) error {
			err := p.deliverCritical(ctx, evt)
			p.recorder.InlineDelivered(err == nil)
			p.logDirect(ctx, evt, err)
			if err != nil {
				return fmt.Errorf("deliver critical event: %w", err)
			}
			evt.DecisionState.Status = event.DecisionSent
			return nil
		})
		if err != nil {
			return evt, err
		}
		p.announce(evt)
		return evt, nil
	}

	switch {
	case duplicate:
		evt.DecisionState.Status = event.DecisionMerged
	case p.async:
		p.deferAttention(&evt)
	default:
		p.attend(ctx, &evt, adaptive)
	}
	if evt.DecisionState.Status == "" {
		evt.DecisionState.Status = p.defaultStatus(evt)
	}
	if evt.DecisionState.Status == event.DecisionQueued && !duplicate && !evt.AttentionPending {
		p.enqueueDelivery(ctx, evt)
	}

	if err := p.eventRepo.Save(ctx, evt); err != nil {
		// Without this, GitHub's retry of this event would be merged as a duplicate and lost.
		p.forgetDedup(evt)
		return evt, fmt.Errorf("persist event: %w", err)
	}
	if p.publisher != nil {
		p.publisher.Publish(stream.Message{Type: stream.TypeEvent, ID: evt.ID, AttentionClass: evt.AttentionClass})
	}
	return evt, nil
}

// checkRedelivery refuses an id that is done or being sent. It reports whether a send that
// never finished left the id behind. An error that is not a refusal (see isRefusal) means that the
// read failed; afterFailedRead then decides.
func (p *Pipeline) checkRedelivery(ctx context.Context, id string) (stale bool, err error) {
	state, err := boundedCall(ctx, lookupTimeout, func(ctx context.Context) (event.ReservationState, error) {
		return p.eventRepo.Lookup(ctx, id)
	})
	if err != nil {
		return false, fmt.Errorf("check duplicate delivery: %w", err)
	}
	switch state {
	case event.ReservationDone:
		return false, ErrDuplicateDelivery
	case event.ReservationInFlight:
		return false, ErrDeliveryInProgress
	}
	return state == event.ReservationStale, nil
}

// isRefusal reports whether err says that the id is done or being sent.
func isRefusal(err error) bool {
	return errors.Is(err, ErrDuplicateDelivery) || errors.Is(err, ErrDeliveryInProgress)
}

// afterFailedRead takes the result of checkRedelivery once policy has decided the class. A failed
// read does not stop a critical event: it goes on to the reservation, which refuses a repeat while
// the store accepts writes (see sendReserved). Every other event answers the error.
func (p *Pipeline) afterFailedRead(evt event.Event, readErr error) error {
	if readErr == nil || evt.AttentionClass != event.AttentionCritical {
		return readErr
	}
	// The id only: a store error can quote the event.
	p.logger.Warn("duplicate read failed; continuing to the critical reservation", "event_id", evt.ID)
	return nil
}

// sendReserved delivers a critical event once, however many requests carry it: it reserves the
// id, runs deliver inline, then stores the decision deliver left in evt. If send or the store fails, or
// either panics, the reservation is released so the sender's retry is processed afresh. A store
// that cannot write the reservation does not block the alert (see sendUnreserved).
//
// deliver is given a context that keeps ctx's values but not its cancellation or deadline: a
// caller that hangs up (GitHub gives up on a webhook after about 10 seconds) must not stop the
// alert. criticalDeliveryTimeout bounds it instead.
func (p *Pipeline) sendReserved(ctx context.Context, evt *event.Event, stale bool, deliver func(context.Context) error) error {
	send := func() error {
		timeout := p.criticalTimeout
		if timeout <= 0 {
			timeout = criticalDeliveryTimeout
		}
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		return deliver(sctx)
	}
	// The call gets its own copy: after the limit it may still run while the send changes evt.
	reserving := evt.Clone()
	_, err := boundedCall(context.WithoutCancel(ctx), reserveTimeout, func(rctx context.Context) (struct{}, error) {
		return struct{}{}, p.eventRepo.Reserve(rctx, reserving, criticalLease)
	})
	if err != nil {
		switch {
		case errors.Is(err, event.ErrReservationDone):
			return ErrDuplicateDelivery
		case errors.Is(err, event.ErrReservationHeld):
			return ErrDeliveryInProgress
		}
		// Fail open: an alert is worth more than the duplicate guard.
		return p.sendUnreserved(evt, send)
	}
	if stale {
		p.logger.Warn("took over a reservation whose send never finished; sending", "event_id", evt.ID)
	}
	// Deferred, so a panic releases too and then carries on to the caller as before.
	completed := false
	defer func() {
		if !completed {
			p.release(*evt)
		}
	}()
	if err := send(); err != nil {
		return err
	}
	// A fresh context: a cancelled request must not leave a sent alert marked "sending".
	cctx, cancel := context.WithTimeout(context.Background(), forgetTimeout)
	defer cancel()
	if err := p.eventRepo.Complete(cctx, *evt); err != nil {
		// As after a failed save: the retry is processed afresh and sends again.
		return fmt.Errorf("persist event: %w", err)
	}
	completed = true
	return nil
}

// sendUnreserved delivers a critical event the store could not reserve (read-only database, full
// disk, statement timeout, rejected payload), then stores the outcome if it can. While the store
// refuses writes a repeat is sent again. Nothing is released: a reservation under this id may
// belong to another request. A failure to store answers as a failed save: the sender retries.
func (p *Pipeline) sendUnreserved(evt *event.Event, send func() error) error {
	// The id only: a store error can quote the event.
	p.logger.Warn("critical reservation failed; sending without the duplicate guard", "event_id", evt.ID)
	if err := send(); err != nil {
		p.forgetDedup(*evt)
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), forgetTimeout)
	defer cancel()
	// Save stores the event if the store has no reservation. Complete finishes a reservation that
	// the store wrote, although Reserve reported an error. Save must run first. A late reservation
	// then finds a stored event, or Complete finds the reservation. In the other order, a late
	// reservation can leave a sent alert with the status "sending".
	err := p.eventRepo.Save(ctx, *evt)
	if err == nil {
		err = p.eventRepo.Complete(ctx, *evt)
	}
	if err != nil {
		p.forgetDedup(*evt)
		return fmt.Errorf("persist event: %w", err)
	}
	return nil
}

// release drops the reservation and the dedup entry of an event that was not stored. A failure
// is only logged: the lease then expires and a retry takes the event over.
func (p *Pipeline) release(evt event.Event) {
	ctx, cancel := context.WithTimeout(context.Background(), forgetTimeout)
	defer cancel()
	if err := p.eventRepo.Release(ctx, evt); err != nil {
		p.logger.Warn("release reservation failed", "event_id", evt.ID, "error", delivery.RedactError(err))
	}
	p.forgetDedup(evt)
}

// enqueueDelivery queues the event for the channels its class is routed to. Only
// events still "queued" get here: a muted, held or merged event stays quiet. A queue
// failure is logged and never fails the event, which is saved either way.
func (p *Pipeline) enqueueDelivery(ctx context.Context, evt event.Event) {
	if p.outbox == nil {
		return
	}
	if _, err := p.outbox.Enqueue(ctx, deliveryMessage(evt)); err != nil {
		p.logger.Warn("queue delivery failed; event kept without delivery", "event_id", evt.ID, "error", delivery.RedactError(err))
	}
}

// logDirect records a critical delivery next to the queued ones.
func (p *Pipeline) logDirect(ctx context.Context, evt event.Event, sendErr error) {
	p.logDirectMessage(ctx, &evt, deliveryMessage(evt), sendErr)
}

// logDirectMessage records an inline delivery of m. Its failure is only logged. It writes on its
// own short context, so a delivery that used up its deadline still leaves its record.
func (p *Pipeline) logDirectMessage(ctx context.Context, evt *event.Event, m delivery.Message, sendErr error) {
	if p.outbox == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), forgetTimeout)
	defer cancel()
	if err := p.outbox.RecordDirect(ctx, m, p.deliverySvc.ProviderName(), sendErr); err != nil {
		p.logger.Warn("log critical delivery failed", "event_id", evt.ID, "error", delivery.RedactError(err))
	}
}

func deliveryMessage(evt event.Event) delivery.Message {
	reason := ""
	if evt.DecisionState != nil {
		reason = evt.DecisionState.Reason
	}
	return delivery.Message{
		EventID: evt.ID, Class: string(evt.AttentionClass), Group: evt.Source, Channels: evt.RouteChannels,
		Title: fmt.Sprintf("[%s] %s/%s", strings.ToUpper(string(evt.AttentionClass)), evt.Source, evt.EventType),
		Body: fmt.Sprintf("%s\nSource: %s\nEvent: %s\nRepository: %s\nReason: %s",
			evt.AttentionClass, evt.Source, evt.EventType, evt.Repository, reason),
	}
}

// applyPreferences lets a person's quiet hours and mutes change a non-critical
// event's outcome. It never runs for critical events: Handle only calls it from
// the non-critical branch, and preferences.Decide refuses critical events too.
func (p *Pipeline) applyPreferences(evt *event.Event) (overridden bool) {
	if evt.AttentionClass == event.AttentionCritical {
		return
	}
	// A person's explicit choice outranks quiet hours and mutes: "never" sends the
	// event to the digest, and "always" keeps it queued whatever the preferences say.
	if p.overrides != nil {
		if d, ok := p.overrides.Decide(*evt); ok {
			evt.DecisionState.Reason = d.Reason
			if d.Mode == overrides.ModeNever {
				evt.AttentionClass = event.AttentionBackground
				evt.DecisionState.Status = event.DecisionDigest
			}
			return true
		}
	}
	if p.prefs == nil {
		return false
	}
	adj, ok := p.prefs.Decide(*evt)
	if !ok {
		return false
	}
	evt.AttentionClass = adj.AttentionClass
	evt.DecisionState.Status = adj.Status
	evt.DecisionState.Reason = adj.Reason
	return false
}

// applyDedup tags the event with its dedup key and thread. It reports whether the
// event duplicates a recent one. Critical events are tagged but never merged, and the check never
// holds them for longer than criticalDedupTimeout.
func (p *Pipeline) applyDedup(ctx context.Context, evt *event.Event) bool {
	if p.deduper == nil {
		return false
	}
	if evt.AttentionClass == event.AttentionCritical {
		// The caller's cancellation is dropped, as for the send: later duplicates must still find
		// this event after its sender hangs up.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), criticalDedupTimeout)
		defer cancel()
	}
	res, err := p.deduper.Check(ctx, *evt)
	if err != nil {
		// Fail open: an unavailable dedup store must never suppress an event.
		p.logger.Warn("dedup check failed; treating event as unique", "event_id", evt.ID, "error", delivery.RedactError(err))
	}
	evt.DedupKey = res.DedupKey
	evt.ThreadID = res.ThreadID
	if !res.Duplicate || evt.AttentionClass == event.AttentionCritical {
		return false
	}
	evt.MergedInto = res.OriginalID
	evt.DecisionState.Reason = "duplicate of " + res.OriginalID
	return true
}

// forgetDedup releases the dedup entry this event created after a failure, using a
// fresh context because the request context may be the reason processing failed.
func (p *Pipeline) forgetDedup(evt event.Event) {
	if p.deduper == nil || evt.DedupKey == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), forgetTimeout)
	defer cancel()
	if err := p.deduper.Forget(ctx, evt.DedupKey, evt.ID); err != nil {
		p.logger.Warn("dedup forget failed", "event_id", evt.ID, "error", err)
	}
}

// defaultStatus is "queued", except for background events when nothing is
// configured to deliver them: those are held for the digest.
func (p *Pipeline) defaultStatus(evt event.Event) string {
	if evt.AttentionClass == event.AttentionBackground && (p.outbox == nil || !p.outbox.RoutedFor(event.AttentionBackground, evt.RouteChannels)) {
		return event.DecisionDigest
	}
	return event.DecisionQueued
}

// applyAttention lets Attention Intelligence refine an event whose rule allows it
// (or that no rule decided). It only ever moves a standard event to background, and
// only for an event that is not critical. A failure keeps the rule's decision.
func (p *Pipeline) applyAttention(ctx context.Context, evt *event.Event, adaptive bool) {
	if p.classifier == nil || !adaptive || evt.AttentionClass != event.AttentionStandard {
		return
	}
	// A person's explicit choice outranks judgement: leave events an override covers alone.
	if p.overrides != nil {
		if _, ok := p.overrides.Decide(*evt); ok {
			return
		}
	}
	cctx, span := p.tracer.Start(ctx, "attention.Classify")
	c, err := p.classifier.Classify(cctx, *evt)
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

func (p *Pipeline) applyPolicy(evt event.Event) (event.Event, bool) {
	decision, matched := p.policyEngine.Evaluate(evt)
	if matched {
		evt.AttentionClass = decision.AttentionClass
		evt.DecisionState = &event.DecisionState{
			Reason:      decision.Reason,
			MatchedRule: decision.MatchedRule,
		}
		evt.RouteChannels = decision.Channels
		return evt, decision.Adaptive
	}
	// No rule decided, so nothing explicit can be second-guessed: the event is adaptive.
	evt.AttentionClass = event.AttentionStandard
	evt.DecisionState = &event.DecisionState{
		Reason: "no matching rule, default standard",
	}
	return evt, true
}

func (p *Pipeline) deliverCritical(ctx context.Context, evt event.Event) error {
	title := fmt.Sprintf("[CRITICAL] %s/%s", evt.Source, evt.EventType)
	message := fmt.Sprintf(
		"Critical alert\nSource: %s\nEvent: %s\nRepository: %s\nReason: %s",
		evt.Source, evt.EventType, evt.Repository, evt.DecisionState.Reason,
	)

	sctx, span := p.tracer.Start(ctx, "delivery.Send")
	err := p.deliverySvc.Send(sctx, notification.NotificationRequest{
		Agent: notification.AgentInfo{
			Name:  "attention-orchestration",
			Group: evt.Source,
		},
		Title:            title,
		Message:          message,
		EmailRecipients:  p.cfg.DefaultEmailRecipients,
		SlackWebhookURLs: p.cfg.SlackWebhookURLs,
		TeamsWebhookURLs: p.cfg.TeamsWebhookURLs,
		SMSRecipients:    p.cfg.SMSRecipients,
	})
	span.End(err)
	return err
}

// waitingMarker is added to an event's reason while it waits for the attention worker.
const waitingMarker = "; waiting for the attention worker"

// WithBudget caps how many standard events interrupt people per window. When it is
// used up, further standard events are held for the next digest with the status
// budget_exceeded. It is never consulted for a critical event, and an "always notify"
// override outranks it. A budget store that fails lets the event through.
func (p *Pipeline) WithBudget(b budget.Budget) *Pipeline {
	p.budget = b
	return p
}

// WithAsyncAttention makes Handle save non-critical events as queued and pending
// instead of deciding on them, leaving classification, preferences, the budget and
// delivery to the attention worker (see ProcessPending). Only enable it when a
// worker is running, or those events will wait. Critical events are unaffected:
// they are always delivered inline.
func (p *Pipeline) WithAsyncAttention() *Pipeline {
	p.async = true
	return p
}

// attend runs the steps that decide how a non-critical event interrupts people.
func (p *Pipeline) attend(ctx context.Context, evt *event.Event, adaptive bool) {
	p.applyAttention(ctx, evt, adaptive)
	overridden := p.applyPreferences(evt)
	p.applyBudget(ctx, evt, overridden)
}

// deferAttention leaves a non-critical event for the attention worker.
func (p *Pipeline) deferAttention(evt *event.Event) {
	evt.DecisionState.Status = event.DecisionQueued
	evt.DecisionState.Reason += waitingMarker
	evt.AttentionPending = true
}

// applyBudget holds a standard event that would interrupt someone when the budget
// is used up. It only counts events that would really be delivered (a standard
// route exists), never touches background events, and never runs for critical ones.
func (p *Pipeline) applyBudget(ctx context.Context, evt *event.Event, overridden bool) {
	if p.budget == nil || overridden || evt.AttentionClass != event.AttentionStandard || evt.DecisionState.Status != "" {
		return
	}
	if p.outbox == nil || !p.outbox.RoutedFor(event.AttentionStandard, evt.RouteChannels) {
		return
	}
	res, err := p.budget.Take(ctx, budget.ScopeWorkspace)
	if err != nil {
		p.recorder.BudgetChecked(budgetUnavailable)
		p.logger.Warn("attention budget unavailable; letting the event through", "event_id", evt.ID, "error", err)
		return
	}
	if res.Allowed {
		p.recorder.BudgetChecked(budgetAllowed)
		return
	}
	p.recorder.BudgetChecked(budgetExceeded)
	evt.DecisionState.Status = event.DecisionBudgetExceeded
	evt.DecisionState.Reason += fmt.Sprintf("; attention budget used (%d of %d interruptions this hour), held for the next digest", res.Used, res.Limit)
}

// ProcessPending finishes the attention step for an event the worker claimed. It
// refuses a critical event: that never waits for a worker and is never throttled.
// The returned event carries the decision to store; delivery is queued here when
// the event will interrupt.
func (p *Pipeline) ProcessPending(ctx context.Context, evt event.Event) (event.Event, error) {
	if !evt.IsDefaultTenant() {
		return evt, ErrTenantEvent
	}
	if evt.AttentionClass == event.AttentionCritical {
		return evt, attention.ErrCritical
	}
	if evt.DecisionState == nil {
		evt.DecisionState = &event.DecisionState{}
	}
	state := *evt.DecisionState
	evt.DecisionState = &state
	evt.DecisionState.Reason = strings.TrimSuffix(evt.DecisionState.Reason, waitingMarker)
	evt.DecisionState.Status = ""

	adaptive, channels := p.ruleNow(evt)
	evt.RouteChannels = channels
	p.attend(ctx, &evt, adaptive)
	p.settle(ctx, &evt)
	p.announce(evt)
	return evt, nil
}

// ReleaseDelayed lets an event that was held for quiet hours go out once they have
// ended. It reports whether the event changed and needs its decision stored; a
// critical event is refused and never changes.
func (p *Pipeline) ReleaseDelayed(ctx context.Context, evt event.Event) (event.Event, bool, error) {
	if !evt.IsDefaultTenant() {
		return evt, false, ErrTenantEvent
	}
	if evt.AttentionClass == event.AttentionCritical {
		return evt, false, attention.ErrCritical
	}
	if evt.DecisionState == nil || evt.DecisionState.Status != event.DecisionDelayed {
		return evt, false, nil
	}
	state := *evt.DecisionState
	evt.DecisionState = &state
	if p.prefs != nil {
		if adj, ok := p.prefs.Decide(evt); ok {
			if adj.Status == event.DecisionDelayed {
				return evt, false, nil // still inside quiet hours
			}
			evt.AttentionClass, evt.DecisionState.Status, evt.DecisionState.Reason = adj.AttentionClass, adj.Status, adj.Reason
			p.announce(evt)
			return evt, true, nil
		}
	}
	evt.DecisionState.Status = ""
	_, evt.RouteChannels = p.ruleNow(evt)
	evt.DecisionState.Reason += "; released after quiet hours"
	p.applyBudget(ctx, &evt, false)
	p.settle(ctx, &evt)
	p.announce(evt)
	return evt, true, nil
}

// settle gives an event its final status when nothing else has, and queues its delivery.
func (p *Pipeline) settle(ctx context.Context, evt *event.Event) {
	if evt.DecisionState.Status == "" {
		evt.DecisionState.Status = p.defaultStatus(*evt)
	}
	if evt.DecisionState.Status == event.DecisionQueued {
		p.enqueueDelivery(ctx, *evt)
	}
}

func (p *Pipeline) announce(evt event.Event) {
	if p.publisher != nil {
		p.publisher.Publish(stream.Message{Type: stream.TypeEvent, ID: evt.ID, AttentionClass: evt.AttentionClass})
	}
}

// ruleNow reads the current rule for an event: whether it is adaptive (an event no rule
// decides is adaptive, as it is at ingest) and the channels it routes to, if any.
func (p *Pipeline) ruleNow(evt event.Event) (adaptive bool, channels []string) {
	if decision, matched := p.policyEngine.Evaluate(evt); matched {
		return decision.Adaptive, decision.Channels
	}
	return true, nil
}

// WithTracer records a span for each step of Handle (pipeline.Handle, policy.Evaluate,
// dedup.Check, attention.Classify and delivery.Send), joined to the caller's trace when
// the context carries one. Without it, nothing is recorded.
func (p *Pipeline) WithTracer(t *telemetry.Tracer) *Pipeline {
	p.tracer = t
	return p
}
