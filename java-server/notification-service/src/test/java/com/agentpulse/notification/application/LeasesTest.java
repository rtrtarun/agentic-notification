package com.agentpulse.notification.application;

import com.agentpulse.notification.domain.DecisionState;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Status;
import com.agentpulse.notification.infrastructure.DigestStores;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.function.Supplier;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Tests the lease rules on the memory store, and the digest limits of this service. */
public class LeasesTest {
    private static final Duration MINUTE = Duration.ofMinutes(1);

    /** The rules for each store. PostgreSQL uses its own clock, thus the waits are real. */
    public static void contract(Leases s, String prefix) throws InterruptedException {
        String name = prefix + "interval";
        assertTrue(s.acquire(name, "a", MINUTE, Duration.ofMillis(500)), "a new schedule is free");
        assertFalse(s.acquire(name, "b", MINUTE, Duration.ZERO), "the lease is held");
        s.release(name, "b");
        assertFalse(s.acquire(name, "b", MINUTE, Duration.ZERO), "only the holder can release");
        s.release(name, "a");
        Thread.sleep(20);
        assertFalse(s.acquire(name, "b", MINUTE, Duration.ofMillis(500)), "the interval has not passed");
        assertTrue(s.acquire(name, "b", MINUTE, Duration.ZERO), "a request does not wait for the interval");

        String crash = prefix + "crash";
        assertTrue(s.acquire(crash, "a", Duration.ofMillis(300), Duration.ZERO));
        assertFalse(s.acquire(crash, "b", MINUTE, Duration.ZERO));
        Thread.sleep(400);
        assertTrue(s.acquire(crash, "b", MINUTE, Duration.ZERO), "the lease of a crashed holder ends");
    }

    private static final Leases DOWN = new Leases() {
        @Override public boolean acquire(String name, String holder, Duration ttl, Duration minGap) {
            throw new Ports.PortException("lease table down", null);
        }

        @Override public void release(String name, String holder) { }
    };

    private static Event held() {
        Event held = Fakes.event("e1", "push");
        held.setAttentionClass("standard");
        held.setDecisionState(new DecisionState("x", "y"));
        held.getDecisionState().setStatus(Status.DIGEST);
        held.setCreatedAt(Instant.now().minusSeconds(1));
        return held;
    }

    private static Digests.Generator generator(Supplier<List<Event>> events, Digests.Store store) {
        Heuristic h = new Heuristic();
        return new Digests.Generator(events, store, h, h, Clock.systemUTC());
    }

    @Test
    void theMemoryStoreKeepsTheContract() throws InterruptedException {
        contract(new Leases.Memory(Clock.systemUTC()), "");
    }

    @Test
    void thePollIsATenthOfTheIntervalAndAMinuteAtMost() {
        assertEquals(Duration.ofMillis(100), Leases.pollEvery(Duration.ofSeconds(1)));
        assertEquals(MINUTE, Leases.pollEvery(Duration.ofHours(24)));
        assertEquals(Duration.ofMillis(1), Leases.pollEvery(Duration.ofNanos(5)));
    }

    @Test
    void withADatabaseThisServiceHasNoDigestSchedule() {
        assertEquals(Duration.ZERO, Digests.scheduleEvery(MINUTE, true));
        assertEquals(MINUTE, Digests.scheduleEvery(MINUTE, false));
    }

    @Test
    void aRunThatIsLongerThanItsLimitStoresNothing() {
        Digests.Store store = new DigestStores.Memory();
        Digests.Generator slow = generator(() -> {
            sleep(20);
            return List.of(held());
        }, store).withRunLimit(Duration.ofMillis(1));
        assertThrows(IllegalStateException.class, () -> slow.generate("sam"));
        assertTrue(store.list(10).isEmpty());
        assertThrows(IllegalStateException.class, () -> slow.generate("sam"), "a failed run does not stay busy");
    }

    private static void sleep(long millis) {
        try {
            Thread.sleep(millis);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    @Test
    void aCriticalEventIsSentInlineWhenTheLeaseStoreFails() throws InterruptedException {
        List<String> order = new ArrayList<>();
        Fakes.RecordingProvider provider = new Fakes.RecordingProvider(order);
        Fakes.CountingClassifier classifier = new Fakes.CountingClassifier();
        Pipeline pipeline = new Pipeline(Fakes.engine(), provider, new Fakes.RecordingRepository(order))
                .withClassifier(classifier);

        CountDownLatch tried = new CountDownLatch(1);
        Retention retention = new Retention(cutoff -> 0, Duration.ofDays(1), Clock.systemUTC(), Duration.ofMillis(10))
                .withLeases(new Leases() {
                    @Override public boolean acquire(String name, String holder, Duration ttl, Duration minGap) {
                        tried.countDown();
                        return DOWN.acquire(name, holder, ttl, minGap);
                    }

                    @Override public void release(String name, String holder) { }
                });
        retention.start();
        try {
            assertTrue(tried.await(5, TimeUnit.SECONDS));
            Event event = pipeline.handle(Fakes.event("c1", "security_advisory"));
            assertEquals(1, provider.sent.size());
            assertEquals(Status.SENT, event.getDecisionState().getStatus());
        } finally {
            retention.stop();
        }

        // A caller holds the digest lease of Go.
        Leases held = new Leases.Memory(Clock.systemUTC());
        assertTrue(held.acquire("digest:workspace", "other", MINUTE, Duration.ZERO));
        Event event = pipeline.handle(Fakes.event("c2", "security_advisory"));
        assertEquals(2, provider.sent.size());
        assertEquals(Status.SENT, event.getDecisionState().getStatus());
        assertEquals(0, classifier.calls);
    }

    @Test
    void aLeaseStoreFailureSkipsThePurge() throws InterruptedException {
        CountDownLatch purged = new CountDownLatch(1);
        Retention retention = new Retention(cutoff -> {
            purged.countDown();
            return 0;
        }, Duration.ofDays(1), Clock.systemUTC(), Duration.ofMillis(10)).withLeases(DOWN);
        retention.start();
        try {
            assertFalse(purged.await(100, TimeUnit.MILLISECONDS), "no purge without the lease");
        } finally {
            retention.stop();
        }
    }
}
