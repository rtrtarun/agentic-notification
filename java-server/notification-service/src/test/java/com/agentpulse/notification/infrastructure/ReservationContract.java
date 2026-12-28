package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Ports.EventRepository;
import com.agentpulse.notification.application.Ports.ReservationState;
import com.agentpulse.notification.application.Ports.ReserveResult;
import com.agentpulse.notification.domain.DecisionState;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Status;

import java.time.Duration;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;

/**
 * Every rule a store must keep for the critical path, the same as Go's reservationContract. It runs on the memory
 * repository always and on PostgreSQL when TEST_DATABASE_URL is set.
 */
final class ReservationContract {
    static final Duration LIVE = Duration.ofMinutes(1);
    /** A negative lease makes a reservation that is already stale, on either store's clock. */
    static final Duration STALE = Duration.ofMinutes(-1);

    private ReservationContract() {}

    static Event reserved(String id) {
        Event e = new Event(id, "github", "security_advisory", "acme/api", Map.of("n", "1"));
        e.setAttentionClass("critical");
        e.setDecisionState(new DecisionState("security", "security"));
        return e;
    }

    private static Event sent(String id) {
        Event e = reserved(id);
        e.getDecisionState().setStatus(Status.SENT);
        return e;
    }

    private static Event stored(EventRepository repo, String id) {
        return repo.listRecent(1000).stream().filter(e -> e.getId().equals(id)).findFirst()
                .orElseThrow(() -> new AssertionError("event " + id + " is not stored"));
    }

    /** {@code prefix} keeps ids apart on a shared database. */
    static void run(EventRepository repo, String prefix) {
        reserveThenComplete(repo, prefix + "complete");
        releaseMakesTheIdFreshAgain(repo, prefix + "release");
        aStaleReservationIsTakenOver(repo, prefix + "stale");
        completeAndReleaseTouchOnlySendingRows(repo, prefix);
        saveTakesOverAStaleReservationOnly(repo, prefix);
    }

    private static void reserveThenComplete(EventRepository repo, String id) {
        assertEquals(ReservationState.ABSENT, repo.lookup(id));
        Event event = reserved(id);
        assertEquals(ReserveResult.RESERVED, repo.reserve(event, LIVE));
        assertEquals("", event.getDecisionState().getStatus(), "reserve does not change the caller's event");
        assertEquals(ReservationState.IN_FLIGHT, repo.lookup(id));
        assertEquals(Status.SENDING, stored(repo, id).getDecisionState().getStatus());
        assertEquals(ReserveResult.HELD, repo.reserve(reserved(id), LIVE));

        Event done = sent(id);
        done.getDecisionState().setReason("security; sent");
        repo.complete(done);
        assertEquals(ReservationState.DONE, repo.lookup(id));
        assertEquals(Status.SENT, stored(repo, id).getDecisionState().getStatus());
        assertEquals("security; sent", stored(repo, id).getDecisionState().getReason());
        assertEquals(ReserveResult.DONE, repo.reserve(reserved(id), LIVE));
    }

    private static void releaseMakesTheIdFreshAgain(EventRepository repo, String id) {
        repo.reserve(reserved(id), LIVE);
        repo.release(reserved(id));
        assertEquals(ReservationState.ABSENT, repo.lookup(id));
        assertEquals(ReserveResult.RESERVED, repo.reserve(reserved(id), LIVE));
    }

    private static void aStaleReservationIsTakenOver(EventRepository repo, String id) {
        repo.reserve(reserved(id), STALE);
        assertEquals(ReservationState.STALE, repo.lookup(id));
        assertEquals(ReserveResult.RESERVED, repo.reserve(reserved(id), LIVE));
        assertEquals(ReservationState.IN_FLIGHT, repo.lookup(id));
    }

    private static void completeAndReleaseTouchOnlySendingRows(EventRepository repo, String prefix) {
        String id = prefix + "finished";
        repo.save(sent(id));
        Event other = sent(id);
        other.getDecisionState().setStatus(Status.QUEUED);
        other.getDecisionState().setReason("changed");
        repo.complete(other);
        repo.release(other);
        assertEquals(Status.SENT, stored(repo, id).getDecisionState().getStatus(), "a finished row does not change");
        assertEquals("security", stored(repo, id).getDecisionState().getReason());

        repo.complete(sent(prefix + "never"));
        assertEquals(ReservationState.ABSENT, repo.lookup(prefix + "never"));
    }

    private static void saveTakesOverAStaleReservationOnly(EventRepository repo, String prefix) {
        String live = prefix + "save-live";
        String stale = prefix + "save-stale";
        repo.reserve(reserved(live), LIVE);
        repo.reserve(reserved(stale), STALE);
        for (String id : new String[] {live, stale}) {
            Event e = sent(id);
            e.setAttentionClass("standard");
            e.getDecisionState().setStatus(Status.QUEUED);
            repo.save(e);
        }
        assertEquals(ReservationState.IN_FLIGHT, repo.lookup(live));
        assertEquals(ReservationState.DONE, repo.lookup(stale));
        assertEquals(Status.QUEUED, stored(repo, stale).getDecisionState().getStatus());
        assertEquals("standard", stored(repo, stale).getAttentionClass());
    }
}
