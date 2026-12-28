package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Ports.EventPurger;
import com.agentpulse.notification.application.Ports.PortException;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

class RetentionTest {
    private static final Instant NOW = Instant.parse("2026-12-27T12:00:00Z");
    private static final Clock CLOCK = Clock.fixed(NOW, ZoneOffset.UTC);
    private static final Duration RETENTION = Duration.ofDays(90);
    private static final Duration SOON = Duration.ofMillis(10);

    private final List<Instant> cutoffs = new CopyOnWriteArrayList<>();

    private EventPurger purger(CountDownLatch calls) {
        return cutoff -> {
            cutoffs.add(cutoff);
            calls.countDown();
            return 3;
        };
    }

    @Test
    void theIntervalIsOneHourAsInGo() {
        assertEquals(Duration.ofHours(1), Retention.INTERVAL);
    }

    @Test
    void itPurgesAtStartWithoutWaitingForTheInterval() throws InterruptedException {
        CountDownLatch calls = new CountDownLatch(1);
        Retention retention = new Retention(purger(calls), RETENTION, CLOCK);
        retention.start();
        try {
            assertTrue(calls.await(5, TimeUnit.SECONDS));
            assertEquals(List.of(NOW.minus(RETENTION)), cutoffs);
        } finally {
            retention.stop();
        }
    }

    @Test
    void itPurgesAgainAfterTheIntervalAndAfterAnError() throws InterruptedException {
        CountDownLatch calls = new CountDownLatch(3);
        Retention retention = new Retention(cutoff -> {
            calls.countDown();
            throw new PortException("purge expired events", new IllegalStateException("database down"));
        }, RETENTION, CLOCK, SOON);
        retention.start();
        retention.start(); // a second start adds no second schedule
        try {
            assertTrue(calls.await(5, TimeUnit.SECONDS), "a failed purge does not stop the schedule");
        } finally {
            retention.stop();
        }
    }

    @Test
    void stopEndsTheSchedule() throws InterruptedException {
        CountDownLatch calls = new CountDownLatch(2);
        Retention retention = new Retention(purger(calls), RETENTION, CLOCK, SOON);
        retention.start();
        assertTrue(calls.await(5, TimeUnit.SECONDS));
        retention.stop();
        Thread.sleep(50); // lets a purge that had already begun finish
        int after = cutoffs.size();
        Thread.sleep(100);
        assertEquals(after, cutoffs.size());
        retention.stop(); // harmless
    }

    @Test
    void zeroRetentionAndAStoreWithoutAPurgerStartNothing() throws InterruptedException {
        CountDownLatch calls = new CountDownLatch(1);
        Retention off = new Retention(purger(calls), Duration.ZERO, CLOCK, SOON);
        off.start();
        Retention none = new Retention(null, RETENTION, CLOCK, SOON);
        none.start();
        assertTrue(!calls.await(100, TimeUnit.MILLISECONDS) && cutoffs.isEmpty());
        off.stop();
        none.stop();
    }
}
