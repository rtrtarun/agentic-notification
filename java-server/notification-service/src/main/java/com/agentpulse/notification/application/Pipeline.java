package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Ports.Adjustment;
import com.agentpulse.notification.application.Ports.Budget;
import com.agentpulse.notification.application.Ports.BudgetResult;
import com.agentpulse.notification.application.Ports.Classification;
import com.agentpulse.notification.application.Ports.Classifier;
import com.agentpulse.notification.application.Ports.EventRepository;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.Outbox;
import com.agentpulse.notification.application.Ports.Preferences;
import com.agentpulse.notification.application.Ports.Recorder;
import com.agentpulse.notification.domain.Attention;
import com.agentpulse.notification.domain.DecisionState;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.PolicyDecision;
import com.agentpulse.notification.domain.Status;
import com.agentpulse.notification.domain.StoredText;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.util.Optional;

/**
 * Runs one event through policy, dedup, delivery and persistence.
 *
 * <p>The sacred invariant: a critical event is decided by rules alone. It never reaches the classifier, the
 * preferences (mutes and quiet hours), the budget or the outbox queue, it is never merged by dedup, and it is
 * delivered inline before it is saved. Every one of those steps is only reachable from the non-critical branch
 * of {@link #handle}.
 */
public final class Pipeline {
    private static final Logger LOG = LoggerFactory.getLogger(Pipeline.class);

    /** Thrown when an event with the same id was already processed, typically a webhook redelivery. */
    public static final class DuplicateDeliveryException extends RuntimeException {
        public DuplicateDeliveryException(String id) {
            super("event already processed: " + id);
        }
    }

    /** Thrown when a critical event could not be delivered or an event could not be saved. */
    public static final class PipelineException extends RuntimeException {
        public PipelineException(String message, Throwable cause) {
            super(message, cause);
        }
    }

    private final PolicyEngine policy;
    private final NotificationProvider provider;
    private final EventRepository repository;
    private Dedup.Deduper deduper;
    private Classifier classifier;
    private Preferences preferences;
    private Budget budget;
    private Overrides.Service overrides;
    private Outbox outbox;
    private Telemetry.Tracer tracer;
    private Recorder recorder = Recorder.NONE;
    private Targets criticalTargets = Targets.none();

    public Pipeline(PolicyEngine policy, NotificationProvider provider, EventRepository repository) {
        this.policy = policy;
        this.provider = provider;
        this.repository = repository;
    }

    /** Enables deduplication and threading. Critical events are tagged but never merged. */
    public Pipeline withDeduper(Dedup.Deduper deduper) {
        this.deduper = deduper;
        return this;
    }

    /** Lets Attention Intelligence refine standard events whose rule allows it. It can only demote. */
    public Pipeline withClassifier(Classifier classifier) {
        this.classifier = classifier;
        return this;
    }

    /** Applies quiet hours and mutes to non-critical events. */
    public Pipeline withPreferences(Preferences preferences) {
        this.preferences = preferences;
        return this;
    }

    /** Applies people's always and never notify choices to non-critical events; they outrank judgement, quiet hours and the budget. */
    /** Records each step as a span (the same names as Go: pipeline.Handle, policy.Evaluate, dedup.Check, attention.Classify, delivery.Send). */
    public Pipeline withTracer(Telemetry.Tracer tracer) {
        this.tracer = tracer;
        return this;
    }

    /** Counts decisions, budget checks and inline deliveries. It observes only. */
    public Pipeline withRecorder(Recorder recorder) {
        this.recorder = GuardedRecorder.of(recorder);
        return this;
    }

    public Pipeline withOverrides(Overrides.Service overrides) {
        this.overrides = overrides;
        return this;
    }

    /** Caps standard interruptions per window. */
    public Pipeline withBudget(Budget budget) {
        this.budget = budget;
        return this;
    }

    /** Where critical events are delivered inline: every configured channel. */
    public Pipeline withCriticalTargets(Targets targets) {
        this.criticalTargets = targets;
        return this;
    }

    /** Queues standard and background deliveries. Without it they are only recorded. */
    public Pipeline withOutbox(Outbox outbox) {
        this.outbox = outbox;
        return this;
    }

    /**
     * Processes one event and returns it with its decision.
     *
     * @throws DuplicateDeliveryException when the event id was already processed
     * @throws PipelineException when a critical delivery or the save fails
     */
    public Event handle(Event incoming) {
        return handle(incoming, null);
    }

    /**
     * Processes one event as a child span of {@code parent} (the request's span, or null for a new trace). The span
     * records the event's source, type and agent trace, then the class, status and rule it got; never the payload.
     */
    public Event handle(Event received, Telemetry.SpanContext parent) {
        // First, so rules, dedup, delivery and storage all see the same text (PostgreSQL refuses U+0000).
        // Event ids never derive from stripped text, so redelivery is recognised as before.
        Event incoming = StoredText.clean(received);
        Telemetry.Span span = Telemetry.start(tracer, parent, "pipeline.Handle");
        span.setAttribute(Telemetry.ATTR_EVENT_SOURCE, incoming.getSource());
        span.setAttribute(Telemetry.ATTR_EVENT_TYPE, incoming.getEventType());
        span.setAttribute(Telemetry.ATTR_AGENT_TRACE_ID, incoming.getTraceId());
        Event[] working = new Event[1];
        try {
            Event out = handleTraced(incoming, span.context(), working);
            decisionAttributes(span, out);
            span.end();
            recorder.decided(out.getAttentionClass(),
                    out.getDecisionState() == null ? "" : out.getDecisionState().getStatus());
            return out;
        } catch (DuplicateDeliveryException e) {
            span.end(); // a redelivery is answered, not failed
            throw e;
        } catch (RuntimeException e) {
            decisionAttributes(span, working[0]);
            span.end(e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage());
            throw e;
        }
    }

    private static void decisionAttributes(Telemetry.Span span, Event event) {
        if (event == null) {
            return;
        }
        span.setAttribute(Telemetry.ATTR_ATTENTION_CLASS, event.getAttentionClass());
        if (event.getDecisionState() != null) {
            span.setAttribute(Telemetry.ATTR_DECISION_STATUS, event.getDecisionState().getStatus());
            span.setAttribute(Telemetry.ATTR_RULE_NAME, event.getDecisionState().getMatchedRule());
        }
    }

    private Event handleTraced(Event incoming, Telemetry.SpanContext ctx, Event[] working) {
        if (repository.exists(incoming.getId())) {
            throw new DuplicateDeliveryException(incoming.getId());
        }

        Event event = incoming.copy();
        working[0] = event;
        Telemetry.Span policySpan = Telemetry.start(tracer, ctx, "policy.Evaluate");
        boolean adaptive = applyPolicy(event);
        policySpan.end();
        Telemetry.Span dedupSpan = Telemetry.start(tracer, ctx, "dedup.Check");
        boolean duplicate = applyDedup(event);
        dedupSpan.end();

        if (event.isCritical()) {
            RuntimeException sendError = null;
            Telemetry.Span sendSpan = Telemetry.start(tracer, ctx, "delivery.Send");
            try {
                deliverCritical(event);
            } catch (RuntimeException e) {
                sendError = e;
            }
            sendSpan.end(sendError == null ? null : String.valueOf(sendError.getMessage()));
            recorder.inlineDelivered(sendError == null);
            logDirect(event, sendError);
            if (sendError != null) {
                forgetDedup(event);
                throw new PipelineException("deliver critical event: " + sendError.getMessage(), sendError);
            }
            event.getDecisionState().setStatus(Status.SENT);
        } else {
            attendNonCritical(event, adaptive, duplicate, ctx);
        }

        try {
            repository.save(event);
        } catch (RuntimeException e) {
            // Without this, GitHub's retry of this event would be merged as a duplicate and lost.
            forgetDedup(event);
            throw new PipelineException("persist event: " + e.getMessage(), e);
        }
        return event;
    }

    private void attendNonCritical(Event event, boolean adaptive, boolean duplicate, Telemetry.SpanContext ctx) {
        DecisionState state = event.getDecisionState();
        if (duplicate) {
            state.setStatus(Status.MERGED);
            return;
        }
        applyAttention(event, adaptive, ctx);
        boolean overridden = applyPreferences(event);
        applyBudget(event, overridden);
        if (state.getStatus().isEmpty()) {
            state.setStatus(defaultStatus(event));
        }
        if (Status.QUEUED.equals(state.getStatus()) && outbox != null) {
            try {
                outbox.enqueue(event);
            } catch (RuntimeException e) {
                // A queue failure never fails the event; it is saved either way.
                LOG.warn("queue delivery failed; event kept without delivery event_id={} error={}",
                        event.getId(), e.getMessage());
            }
        }
    }

    /** Returns true when the matched rule lets Attention Intelligence refine the outcome. */
    private boolean applyPolicy(Event event) {
        Optional<PolicyDecision> decision = policy.evaluate(event);
        if (decision.isPresent()) {
            PolicyDecision d = decision.get();
            event.setAttentionClass(d.attentionClass());
            event.setDecisionState(new DecisionState(d.reason(), d.matchedRule()));
            event.setRouteChannels(d.channels());
            return d.adaptive();
        }
        // No rule decided, so nothing explicit can be second-guessed: the event is adaptive.
        event.setAttentionClass(Attention.STANDARD);
        event.setDecisionState(new DecisionState("no matching rule, default standard", ""));
        return true;
    }

    /** Tags the event with its key and thread; returns true only for a non-critical duplicate. */
    private boolean applyDedup(Event event) {
        if (deduper == null) {
            return false;
        }
        Dedup.Result result;
        try {
            result = deduper.check(event);
        } catch (RuntimeException e) {
            // Fail open: an unavailable dedup store must never suppress an event. It is still threaded and keyed.
            LOG.warn("dedup check failed; treating event as unique event_id={} error={}", event.getId(), e.getMessage());
            event.setDedupKey(Dedup.dedupKey(event));
            event.setThreadId(Dedup.threadId(event));
            return false;
        }
        event.setDedupKey(result.dedupKey());
        event.setThreadId(result.threadId());
        if (!result.duplicate() || event.isCritical()) {
            return false;
        }
        event.setMergedInto(result.originalId());
        event.getDecisionState().setReason("duplicate of " + result.originalId());
        return true;
    }

    private void forgetDedup(Event event) {
        if (deduper == null || event.getDedupKey().isEmpty()) {
            return;
        }
        try {
            deduper.forget(event.getDedupKey(), event.getId());
        } catch (RuntimeException e) {
            LOG.warn("dedup forget failed event_id={} error={}", event.getId(), e.getMessage());
        }
    }

    /** Only ever moves a standard event to background; a failure keeps the rule's decision. */
    private void applyAttention(Event event, boolean adaptive, Telemetry.SpanContext ctx) {
        if (classifier == null || !adaptive || !Attention.STANDARD.equals(event.getAttentionClass())) {
            return;
        }
        // A person's explicit choice outranks judgement: leave events an override covers alone.
        if (overrides != null && overrides.decide(event).isPresent()) {
            return;
        }
        Classification c;
        Telemetry.Span span = Telemetry.start(tracer, ctx, "attention.Classify");
        try {
            c = classifier.classify(event);
            span.end();
        } catch (RuntimeException e) {
            span.end(String.valueOf(e.getMessage()));
            LOG.warn("classification failed; keeping the rule's decision event_id={} error={}",
                    event.getId(), e.getMessage());
            return;
        }
        event.getDecisionState().setModelVersion(c.model());
        event.getDecisionState().setConfidence(c.confidence());
        event.getDecisionState().setReason(event.getDecisionState().getReason() + "; attention " + c.reason());
        if (Attention.BACKGROUND.equals(c.attentionClass())) {
            event.setAttentionClass(Attention.BACKGROUND);
        }
    }

    /**
     * Returns true when a person's override decided the event, which also exempts it from the budget. It never
     * runs for a critical event: {@link #handle} only calls it from the non-critical branch, and this refuses a
     * critical event too, so quiet hours, mutes and overrides cannot capture one even if that branch is refactored.
     */
    boolean applyPreferences(Event event) {
        if (event.isCritical()) {
            return false;
        }
        // A person's explicit choice outranks quiet hours and mutes: "never" sends the event to the digest, and
        // "always" keeps it queued whatever the preferences say.
        if (overrides != null) {
            Optional<Overrides.Decision> decision = overrides.decide(event);
            if (decision.isPresent()) {
                event.getDecisionState().setReason(decision.get().reason());
                if (Overrides.NEVER.equals(decision.get().mode())) {
                    event.setAttentionClass(Attention.BACKGROUND);
                    event.getDecisionState().setStatus(Status.DIGEST);
                }
                return true;
            }
        }
        if (preferences == null) {
            return false;
        }
        Optional<Adjustment> adjustment = preferences.decide(event);
        if (adjustment.isEmpty()) {
            return false;
        }
        Adjustment a = adjustment.get();
        event.setAttentionClass(a.attentionClass());
        event.getDecisionState().setStatus(a.status());
        event.getDecisionState().setReason(a.reason());
        return false;
    }

    /** Holds a standard event that would interrupt someone once the budget is used up. */
    private void applyBudget(Event event, boolean overridden) {
        DecisionState state = event.getDecisionState();
        if (budget == null || overridden || !Attention.STANDARD.equals(event.getAttentionClass()) || !state.getStatus().isEmpty()) {
            return;
        }
        if (outbox == null || !outbox.routed(Attention.STANDARD, event.getRouteChannels())) {
            return;
        }
        BudgetResult result;
        try {
            result = budget.take();
        } catch (RuntimeException e) {
            recorder.budgetChecked("unavailable");
            LOG.warn("attention budget unavailable; letting the event through event_id={} error={}",
                    event.getId(), e.getMessage());
            return;
        }
        recorder.budgetChecked(result.allowed() ? "allowed" : "exceeded");
        if (result.allowed()) {
            return;
        }
        state.setStatus(Status.BUDGET_EXCEEDED);
        state.setReason(state.getReason() + "; attention budget used (" + result.used() + " of " + result.limit()
                + " interruptions this hour), held for the next digest");
    }

    /** "queued", except background events with nowhere to go: those are held for the digest. */
    private String defaultStatus(Event event) {
        boolean background = Attention.BACKGROUND.equals(event.getAttentionClass());
        if (background && (outbox == null || !outbox.routed(Attention.BACKGROUND, event.getRouteChannels()))) {
            return Status.DIGEST;
        }
        return Status.QUEUED;
    }

    /** Logs a critical delivery next to the queued ones. It decides nothing and never fails the event. */
    private void logDirect(Event event, RuntimeException sendError) {
        if (outbox == null) {
            return;
        }
        try {
            outbox.recordDirect(event, provider.name(), sendError);
        } catch (RuntimeException e) {
            LOG.warn("log critical delivery failed event_id={} error={}", event.getId(), Delivery.redact(e.getMessage()));
        }
    }

    private void deliverCritical(Event event) {
        String title = "[CRITICAL] " + event.getSource() + "/" + event.getEventType();
        String message = "Critical alert\nSource: " + event.getSource()
                + "\nEvent: " + event.getEventType()
                + "\nRepository: " + event.getRepository()
                + "\nReason: " + event.getDecisionState().getReason();
        provider.send(new Notification(title, message, "attention-orchestration", "", event.getSource(), criticalTargets));
    }
}
