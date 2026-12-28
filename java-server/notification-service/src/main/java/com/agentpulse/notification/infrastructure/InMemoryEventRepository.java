package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Ports.EventRepository;
import com.agentpulse.notification.application.Ports.ReservationState;
import com.agentpulse.notification.application.Ports.ReserveResult;
import com.agentpulse.notification.domain.DecisionState;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Status;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/** Keeps events in memory. Used when no database is configured, and in tests. */
public final class InMemoryEventRepository implements EventRepository {
    private final Clock clock;
    private final List<Event> events = new ArrayList<>();
    /** The lease of each event that is being sent. */
    private final Map<String, Instant> reservedUntil = new HashMap<>();

    public InMemoryEventRepository(Clock clock) {
        this.clock = clock;
    }

    @Override
    public synchronized void save(Event event) {
        int i = indexOf(event.getId());
        if (i >= 0) {
            // A stale reservation is what a crashed send left behind; it is replaced, as in PostgreSQL.
            if (!stale(events.get(i))) {
                return;
            }
            remove(i);
        }
        events.add(stamped(event.copy()));
    }

    @Override
    public synchronized ReservationState lookup(String id) {
        int i = indexOf(id);
        if (i < 0) {
            return ReservationState.ABSENT;
        }
        Event e = events.get(i);
        if (!sending(e)) {
            return ReservationState.DONE;
        }
        return stale(e) ? ReservationState.STALE : ReservationState.IN_FLIGHT;
    }

    @Override
    public synchronized ReserveResult reserve(Event event, Duration lease) {
        int i = indexOf(event.getId());
        if (i >= 0) {
            if (!sending(events.get(i))) {
                return ReserveResult.DONE;
            }
            if (!stale(events.get(i))) {
                return ReserveResult.HELD;
            }
            remove(i);
        }
        Event stored = event.copy();
        if (stored.getDecisionState() == null) {
            stored.setDecisionState(new DecisionState("", ""));
        }
        stored.getDecisionState().setStatus(Status.SENDING);
        events.add(stamped(stored));
        reservedUntil.put(stored.getId(), clock.instant().plus(lease));
        return ReserveResult.RESERVED;
    }

    @Override
    public synchronized void complete(Event event) {
        int i = indexOf(event.getId());
        if (i < 0 || !sending(events.get(i))) {
            return;
        }
        Event stored = event.copy();
        if (stored.getCreatedAt() == null) {
            stored.setCreatedAt(events.get(i).getCreatedAt());
        }
        events.set(i, stored);
        reservedUntil.remove(event.getId());
    }

    @Override
    public synchronized void release(Event event) {
        int i = indexOf(event.getId());
        if (i >= 0 && sending(events.get(i))) {
            remove(i);
        }
    }

    @Override
    public synchronized boolean exists(String id) {
        return events.stream().anyMatch(e -> e.getId().equals(id));
    }

    /**
     * Newest first in the PostgreSQL order ({@code created_at DESC, id DESC}), whatever order events were saved in,
     * so a run without a database orders events stored at the same instant exactly as one with it does (and as Go).
     */
    @Override
    public synchronized List<Event> listRecent(int limit) {
        return events.stream()
                .sorted(Comparator.comparing(Event::getCreatedAt).thenComparing(Event::getId).reversed())
                .limit(Math.max(0, limit))
                .map(Event::copy)
                .toList();
    }

    // The helpers below need the monitor held.

    private Event stamped(Event stored) {
        if (stored.getCreatedAt() == null) {
            stored.setCreatedAt(clock.instant());
        }
        return stored;
    }

    private int indexOf(String id) {
        for (int i = 0; i < events.size(); i++) {
            if (events.get(i).getId().equals(id)) {
                return i;
            }
        }
        return -1;
    }

    private void remove(int i) {
        reservedUntil.remove(events.remove(i).getId());
    }

    private static boolean sending(Event e) {
        return e.getDecisionState() != null && Status.SENDING.equals(e.getDecisionState().getStatus());
    }

    /** A reservation whose lease has passed. */
    private boolean stale(Event e) {
        return sending(e) && reservedUntil.get(e.getId()).isBefore(clock.instant());
    }
}
