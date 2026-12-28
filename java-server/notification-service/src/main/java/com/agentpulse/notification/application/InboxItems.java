package com.agentpulse.notification.application;

import com.agentpulse.notification.domain.Attention;
import com.agentpulse.notification.domain.DecisionState;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Level;
import com.agentpulse.notification.domain.Outcome;
import com.agentpulse.notification.domain.Status;

import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/**
 * The read-only inbox projection, ported from the Go {@code inbox} package: an event beside what a person did with it.
 * It never changes an event or its decision.
 */
public final class InboxItems {
    /**
     * One person's handling of one event, as the Go service stores it in {@code notification_state}. A time that is not
     * set is null and {@code priorityOverride} is empty when there is none.
     */
    public record State(String eventId, Instant readAt, Instant archivedAt, Instant deletedAt, Instant acknowledgedAt,
                        Instant resolvedAt, Instant snoozedUntil, String priorityOverride, Instant updatedAt) {
        /** The state of an event nobody has touched. */
        public static State untouched(String eventId) {
            return new State(eventId, null, null, null, null, null, null, "", null);
        }
    }

    /** One action of a person on one event, from {@code event_trail}. */
    public record TrailRow(String eventId, String step, String detail, Instant at) {}

    /** One row of the inbox: an event summary plus the person's state. */
    public record Item(String id, String source, String eventType, String repository, String attentionClass,
                       String priority, String outcome, DecisionState decisionState, String threadId, String mergedInto,
                       int repeatCount, Instant createdAt, Instant updatedAt, Instant readAt, Instant archivedAt,
                       Instant acknowledgedAt, Instant resolvedAt, Instant snoozedUntil, String priorityOverride) {
        public boolean read() {
            return readAt != null;
        }
    }

    private InboxItems() {}

    /**
     * Critical is always critical; a stored override cannot lower it. A standard event that was sent is high, else
     * normal; a background event is low. A person's override applies only to events that are not critical.
     */
    public static String levelOf(Event e, State s) {
        if (Attention.CRITICAL.equals(e.getAttentionClass())) {
            return Level.CRITICAL;
        }
        if (!s.priorityOverride().isEmpty()) {
            return s.priorityOverride();
        }
        if (Attention.BACKGROUND.equals(e.getAttentionClass())) {
            return Level.LOW;
        }
        return Status.SENT.equals(status(e)) ? Level.HIGH : Level.NORMAL;
    }

    /** Names what the pipeline did with the event. */
    public static String outcomeOf(Event e) {
        if (!e.getMergedInto().isEmpty()) {
            return Outcome.MERGED;
        }
        return switch (status(e)) {
            case Status.MERGED -> Outcome.MERGED;
            case Status.SENT -> Outcome.DELIVERED;
            case Status.QUEUED, Status.DELAYED, Status.DIGEST -> Outcome.HELD;
            case Status.BUDGET_EXCEEDED -> Outcome.SUPPRESSED;
            default -> Outcome.RECORDED;
        };
    }

    private static String status(Event e) {
        return e.getDecisionState() == null ? "" : e.getDecisionState().getStatus();
    }

    /**
     * Every visible item of these events, archived ones included, newest first. A deleted notification is left out.
     * The repeat count of an original is the number of events merged into it.
     */
    public static List<Item> items(List<Event> events, Map<String, State> states) {
        Map<String, Integer> repeats = new HashMap<>();
        for (Event e : events) {
            if (!e.getMergedInto().isEmpty()) {
                repeats.merge(e.getMergedInto(), 1, Integer::sum);
            }
        }
        List<Item> items = new ArrayList<>(events.size());
        for (Event e : events) {
            State s = states.getOrDefault(e.getId(), State.untouched(e.getId()));
            if (s.deletedAt() == null) {
                items.add(item(e, s, repeats.getOrDefault(e.getId(), 0)));
            }
        }
        items.sort(Comparator.comparing(Item::createdAt).thenComparing(Item::id, InboxItems::byteOrder).reversed());
        return items;
    }

    private static Item item(Event e, State s, int repeatCount) {
        Instant updated = e.getCreatedAt();
        if (s.updatedAt() != null && s.updatedAt().isAfter(updated)) {
            updated = s.updatedAt();
        }
        return new Item(e.getId(), e.getSource(), e.getEventType(), e.getRepository(), e.getAttentionClass(),
                levelOf(e, s), outcomeOf(e), e.getDecisionState(), e.getThreadId(), e.getMergedInto(), repeatCount,
                e.getCreatedAt(), updated, s.readAt(), s.archivedAt(), s.acknowledgedAt(), s.resolvedAt(),
                s.snoozedUntil(), s.priorityOverride());
    }

    /** Orders strings by their UTF-8 bytes, as Go compares them. */
    static int byteOrder(String a, String b) {
        return Arrays.compareUnsigned(a.getBytes(StandardCharsets.UTF_8), b.getBytes(StandardCharsets.UTF_8));
    }
}
