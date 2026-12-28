package com.agentpulse.notification.application;

import com.agentpulse.notification.domain.DecisionState;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Status;
import com.agentpulse.notification.infrastructure.DigestStores;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Tests the lease rules on the memory store. Each schedule must run only with its lease. */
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

    private static Digests.Generator generator(Digests.Store store, Leases leases) {
        Event held = Fakes.event("e1", "push");
        held.setAttentionClass("standard");
        held.setDecisionState(new DecisionState("x", "y"));
        held.getDecisionState().setStatus(Status.DIGEST);
        held.setCreatedAt(Instant.now().minusSeconds(1));
        Heuristic h = new Heuristic();
        return new Digests.Generator(() -> List.of(held), store, h, h, Clock.systemUTC()).withLeases(leases);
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
    void aRequestIsRefusedWhileTheDigestLeaseIsHeld() {
        Leases leases = new Leases.Memory(Clock.systemUTC());
        Digests.Store store = new DigestStores.Memory();
        Runnable release = Leases.take(leases, Leases.DIGEST_WORKSPACE, MINUTE, Duration.ZERO).orElseThrow();
        assertThrows(Digests.InProgressException.class, () -> generator(store, leases).generate("sam"));
        assertTrue(store.list(1).isEmpty());
        release.run();
    }

    @Test
    void twoReplicasMakeOneScheduledDigestInAnInterval() {
        Leases leases = new Leases.Memory(Clock.systemUTC());
        Digests.Store first = new DigestStores.Memory();
        Digests.Store second = new DigestStores.Memory();
        new Digests.Scheduler(generator(first, leases), Duration.ofHours(1)).runOnce();
        new Digests.Scheduler(generator(second, leases), Duration.ofHours(1)).runOnce();
        assertEquals(1, first.list(10).size());
        assertTrue(second.list(10).isEmpty());
    }

    @Test
    void aLeaseStoreFailureSkipsTheRunAndStopsNothing() throws InterruptedException {
        Digests.Store store = new DigestStores.Memory();
        new Digests.Scheduler(generator(store, DOWN), Duration.ofHours(1)).runOnce();
        assertTrue(store.list(10).isEmpty());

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
