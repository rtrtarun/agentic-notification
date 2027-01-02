package com.agentpulse.notification.application;

import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Rule;

import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.Map;
import java.util.Optional;

/**
 * The ports the application depends on. Infrastructure implements them; nothing here knows about SQL, SMTP, Redis
 * or HTTP. A critical event only ever uses {@link EventRepository}, {@link NotificationProvider} and the logging
 * half of {@link Outbox}; the classifier, preferences, budget and the queue are never consulted for it.
 */
public final class Ports {
    private Ports() {}

    /** Thrown by a port when its backing store or channel fails. */
    public static final class PortException extends RuntimeException {
        public PortException(String message, Throwable cause) {
            super(message, cause);
        }
    }

    /** What is known about an event id before it is delivered. */
    public enum ReservationState {
        /** No event has the id. */
        ABSENT,
        /** The event was processed; a repeat is a duplicate. */
        DONE,
        /** The event is being sent and its lease holds. */
        IN_FLIGHT,
        /** A send never finished and its lease passed. */
        STALE
    }

    /** How {@link EventRepository#reserve} ended. */
    public enum ReserveResult {
        RESERVED,
        /** The event was already processed. */
        DONE,
        /** Another send of the event holds it. */
        HELD
    }

    /**
     * Persists events. {@code save} is idempotent on the event id, except that it replaces a reservation whose lease
     * has passed.
     *
     * <p>{@code lookup}, {@code reserve}, {@code complete} and {@code release} make sure one critical event is sent
     * by one request at a time: the event is stored as "sending" before delivery and completed or released after it.
     * Like {@code exists}, {@code lookup} and {@code reserve} see every tenant, because an id is unique across the
     * table; {@code complete} and {@code release} change only a console event.
     */
    public interface EventRepository {
        void save(Event event);

        boolean exists(String id);

        /** Says whether the id is unknown, done, being sent, or left by a send whose lease passed. */
        ReservationState lookup(String id);

        /**
         * Atomically stores the event as "sending" for {@code lease}, taking over a reservation whose lease passed. Of
         * any number of concurrent callers at most one gets {@link ReserveResult#RESERVED}. The event passed in is
         * not changed.
         */
        ReserveResult reserve(Event event, Duration lease);

        /** Stores the final decision of a reserved event. Changes nothing unless the event is still "sending". */
        void complete(Event event);

        /** Removes the reservation of an event that was not sent. Changes nothing unless it is still "sending". */
        void release(Event event);

        /** The most recent events, newest first, at most {@code limit}. */
        List<Event> listRecent(int limit);
    }

    /**
     * What people did with the console workspace's events. Read only: the Go service is the only writer until
     * milestone 43.
     */
    public interface InboxStateReader {
        /** Every stored state, by event id. An event nobody touched has no entry. */
        Map<String, InboxItems.State> all();

        /** The newest actions across all events, newest first, at most {@code limit}. */
        List<InboxItems.TrailRow> recentTrail(int limit);
    }

    /**
     * Deletes old events for the retention policy. Only the PostgreSQL store has it, as in Go.
     */
    public interface EventPurger {
        /**
         * Deletes the events created before {@code cutoff} and returns how many. It covers every tenant,
         * deliberately: retention applies to the whole deployment.
         */
        long deleteOlderThan(Instant cutoff);
    }

    /** What a provider is asked to deliver, and to whom. */
    public record Notification(String title, String message, String agentName, String agentOwner, String agentGroup,
                               Targets targets) {}

    /** Delivers a notification to the targets it carries. Implementations throw {@link PortException} on failure. */
    public interface NotificationProvider {
        void send(Notification notification);

        String name();
    }

    /**
     * Sends one plain-text account mail. Account mail is not an event. It does not go through the pipeline, the
     * delivery queue or a budget. Implementations throw {@link PortException} on failure.
     */
    public interface Mailer {
        void send(String to, String subject, String text);
    }

    /** Sends one text message. The one place the service talks to a carrier. Implementations throw on failure. */
    public interface SmsGateway {
        /** Identifies the gateway in logs ("mock", "http"). */
        String name();

        /** Delivers {@code text} to one E.164 number. */
        void send(String to, String text);
    }

    /** What Attention Intelligence decided for one event. */
    public record Classification(String attentionClass, String model, double confidence, String reason, int score) {
        /** A classification that carries no score (0). */
        public Classification(String attentionClass, String model, double confidence, String reason) {
            this(attentionClass, model, confidence, reason, 0);
        }
    }

    /** Layer 2. The pipeline never calls it for a critical event and only accepts "background" back. */
    public interface Classifier {
        Classification classify(Event event);
    }

    /** A person's quiet hours or mute changing the outcome of a non-critical event. */
    public record Adjustment(String attentionClass, String status, String reason) {}

    /** Quiet hours and mutes. Consulted only for events that are not critical. */
    public interface Preferences {
        Optional<Adjustment> decide(Event event);
    }

    /** Result of taking one interruption from the budget. */
    public record BudgetResult(boolean allowed, int used, int limit) {}

    /** Caps how many standard events interrupt people per window. Never consulted for a critical event. */
    public interface Budget {
        BudgetResult take();
    }

    /** Queues non-critical deliveries and logs critical ones. A routing table plus a queue; nothing decides by model. */
    public interface Outbox {
        /** Reports whether a class has a configured channel to be delivered to. */
        boolean routed(String attentionClass);

        /** As {@link #routed(String)}, but a rule's channel override, when it has one, replaces the class's channels. */
        default boolean routed(String attentionClass, List<String> override) {
            return routed(attentionClass);
        }

        /** Queues the event for the channels its class is routed to. Never called for a critical event. */
        void enqueue(Event event);

        /** Logs an inline (critical) delivery next to the queued ones. It decides nothing; its failure is only logged. */
        void recordDirect(Event event, String channels, RuntimeException sendError);
    }

    /** Keeps the ordered rule list. */
    public interface RuleStore {
        List<Rule> list();

        /** Stores exactly this list, in this order, all or nothing. */
        void replace(List<Rule> rules);
    }

    /**
     * Counts what the service decided and delivered. It observes only: nothing reads a count to decide, an
     * implementation never blocks and never throws, and every method does nothing by default.
     */
    public interface Recorder {
        Recorder NONE = new Recorder() {};

        /** One accepted {@code /notify} request. */
        default void notificationAccepted() {}

        /** One decision returned at ingest. */
        default void decided(String attentionClass, String status) {}

        /** One consultation of the attention budget: allowed, exceeded or unavailable. */
        default void budgetChecked(String result) {}

        /** One finished inline delivery of a critical event. */
        default void inlineDelivered(boolean ok) {}

        /** One stored digest and the events it covers. */
        default void digestStored(int events) {}

        /** One finished dispatcher attempt: sent, retry or dead. */
        default void deliveryAttempted(String channel, String result) {}

        /** One job dead-lettered by a channel's daily cap. */
        default void deliveryCapped(String channel) {}
    }

    /** Keeps the delivery queue. */
    public interface DeliveryStore {
        /** Adds a pending job; false, and nothing changes, when a job for the same event and channel exists. */
        boolean enqueue(Delivery.Job job);

        /** Stores or replaces the log entry of an inline delivery. */
        void record(Delivery.Job job);

        /** Leases up to {@code limit} due jobs and counts the attempt. Several instances may claim at once. */
        List<Delivery.Job> claim(Instant now, Duration lease, int limit);

        void complete(String id, Instant now);

        /** Records an error. A null {@code retryAt} moves the job to dead. */
        void fail(String id, String error, Instant retryAt, Instant now);

        /** Moves a dead job back to pending, due now, with its attempts reset. */
        void requeue(String id, Instant now);

        /** Newest first. */
        List<Delivery.Job> list(int limit);

        Map<String, Integer> counts();

        /**
         * How many jobs are pending, sending or dead, for the queue gauge. It counts every tenant, deliberately:
         * the metrics describe the whole deployment, and carry no tenant label.
         */
        Map<String, Integer> depth();

        /**
         * How many jobs of the channel were sent at or after {@code since}. It counts every tenant, deliberately:
         * the daily cap it serves limits what the whole deployment spends.
         */
        int countSent(String channel, Instant since);
    }
}
