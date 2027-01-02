package com.agentpulse.notification.application;

import com.agentpulse.notification.infrastructure.MemoryAccountStore;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The loop that deletes old account link tokens (milestone 47b), with the same period as the Go retention loop. */
class TokenPurgeTest {
    private static final Instant NOW = Instant.parse("2027-01-02T12:00:00Z");

    @Test
    void theIntervalIsOneHourAsInGoAndTokensAreKeptForSevenDays() {
        assertEquals(Duration.ofHours(1), TokenPurge.INTERVAL);
        assertEquals(Duration.ofDays(7), Accounts.Service.TOKEN_RETENTION);
    }

    @Test
    void theCutoffIsSevenDaysBeforeNowOnTheClockOfTheService() {
        AtomicReference<Instant> cutoff = new AtomicReference<>();
        MemoryAccountStore base = new MemoryAccountStore();
        Accounts.Store spy = (Accounts.Store) java.lang.reflect.Proxy.newProxyInstance(
                Accounts.Store.class.getClassLoader(), new Class<?>[] {Accounts.Store.class}, (proxy, method, args) -> {
                    if (method.getName().equals("deleteStaleTokens")) {
                        cutoff.set((Instant) args[0]);
                        return null;
                    }
                    return method.invoke(base, args);
                });
        Accounts.Service service = new Accounts.Service(spy, Duration.ofHours(1), Clock.fixed(NOW, ZoneOffset.UTC));
        service.purgeTokens();
        assertEquals(NOW.minus(Duration.ofDays(7)), cutoff.get());
    }

    @Test
    void itPurgesAtStartAndThenAgainAfterTheInterval() throws InterruptedException {
        CountDownLatch runs = new CountDownLatch(3);
        TokenPurge purge = new TokenPurge(runs::countDown, Duration.ofMillis(10));
        purge.start();
        purge.start(); // a second start changes nothing
        try {
            assertTrue(runs.await(5, TimeUnit.SECONDS));
        } finally {
            purge.stop();
        }
    }

    @Test
    void aFailingPurgeDoesNotStopTheLoopAndAStoppedLoopStaysStopped() throws InterruptedException {
        AtomicInteger calls = new AtomicInteger();
        CountDownLatch enough = new CountDownLatch(2);
        TokenPurge purge = new TokenPurge(() -> {
            calls.incrementAndGet();
            enough.countDown();
            throw new IllegalStateException("database down");
        }, Duration.ofMillis(10));
        purge.start();
        assertTrue(enough.await(5, TimeUnit.SECONDS));
        purge.stop();
        Thread.sleep(100);
        int after = calls.get();
        Thread.sleep(100);
        assertEquals(after, calls.get());
    }
}
