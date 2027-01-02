package com.agentpulse.notification.application;

import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneId;
import java.time.ZoneOffset;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.ArrayList;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The same rules as the Go tests of {@code pkg/ratelimit}, with a clock that the test moves. */
class RateLimiterTest {
    /** A clock that moves only when the test says so. */
    private static final class Manual extends Clock {
        private volatile Instant now = Instant.parse("2027-01-01T00:00:00Z");

        void advance(Duration d) {
            now = now.plus(d);
        }

        @Override public ZoneId getZone() { return ZoneOffset.UTC; }
        @Override public Clock withZone(ZoneId zone) { return this; }
        @Override public Instant instant() { return now; }
    }

    private final Manual clock = new Manual();

    @Test
    void aBucketHoldsOneMinuteOfRequests() {
        RateLimiter limiter = new RateLimiter(3, clock);
        for (int i = 0; i < 3; i++) {
            assertTrue(limiter.allow("k").allowed(), "request " + i);
        }
        RateLimiter.Result refused = limiter.allow("k");
        assertFalse(refused.allowed());
        assertEquals(20, refused.retryAfterSeconds(), "one token of 3 per minute takes 20 seconds");
    }

    @Test
    void aBucketRefillsContinuously() {
        RateLimiter limiter = new RateLimiter(60, clock);
        for (int i = 0; i < 60; i++) {
            assertTrue(limiter.allow("k").allowed());
        }
        assertFalse(limiter.allow("k").allowed());
        clock.advance(Duration.ofSeconds(1));
        assertTrue(limiter.allow("k").allowed(), "one token came back");
        assertFalse(limiter.allow("k").allowed());
        clock.advance(Duration.ofSeconds(10));
        for (int i = 0; i < 10; i++) {
            assertTrue(limiter.allow("k").allowed(), "token " + i);
        }
        assertFalse(limiter.allow("k").allowed());
    }

    @Test
    void aRefusedRequestTakesNoToken() {
        RateLimiter limiter = new RateLimiter(1, clock);
        assertTrue(limiter.allow("k").allowed());
        for (int i = 0; i < 5; i++) {
            assertFalse(limiter.allow("k").allowed());
        }
        clock.advance(Duration.ofMinutes(1));
        assertTrue(limiter.allow("k").allowed(), "the refused requests did not delay the refill");
    }

    @Test
    void retryAfterIsRoundedUpToWholeSeconds() {
        RateLimiter limiter = new RateLimiter(1, clock);
        limiter.allow("k");
        assertEquals(60, limiter.allow("k").retryAfterSeconds());
        clock.advance(Duration.ofMillis(500));
        assertEquals(60, limiter.allow("k").retryAfterSeconds(), "59.5 seconds rounds up to 60");
        clock.advance(Duration.ofMillis(500));
        assertEquals(59, limiter.allow("k").retryAfterSeconds());
    }

    @Test
    void eachKeyHasItsOwnBucket() {
        RateLimiter limiter = new RateLimiter(1, clock);
        assertTrue(limiter.allow("events|service").allowed());
        assertFalse(limiter.allow("events|service").allowed());
        assertTrue(limiter.allow("webhook|github").allowed());
    }

    @Test
    void aFloodIsReportedOnceEachMinute() {
        RateLimiter limiter = new RateLimiter(1, clock);
        limiter.allow("k");
        assertTrue(limiter.allow("k").report(), "the first refusal is reported");
        assertFalse(limiter.allow("k").report());
        clock.advance(Duration.ofSeconds(59));
        assertFalse(limiter.allow("k").report());
        clock.advance(Duration.ofSeconds(1));
        limiter.allow("k"); // takes the new token
        assertTrue(limiter.allow("k").report(), "a minute later, the next refusal is reported");
    }

    @Test
    void theNumberOfBucketsIsBounded() {
        RateLimiter limiter = new RateLimiter(10, clock, 4);
        for (int i = 0; i < 4; i++) {
            limiter.allow("k" + i);
        }
        assertEquals(4, limiter.size());
        // All four are in use now: the cap clears them all before the new key.
        limiter.allow("new");
        assertEquals(1, limiter.size());
    }

    @Test
    void fullBucketsAreRemovedBeforeBucketsInUse() {
        RateLimiter limiter = new RateLimiter(10, clock, 3);
        limiter.allow("a");
        limiter.allow("b");
        limiter.allow("c");
        clock.advance(Duration.ofMinutes(1)); // every bucket is full again
        limiter.allow("d");
        assertEquals(1, limiter.size(), "idle buckets went first");
        // A bucket in use stays when room is made by removing only full buckets.
        limiter.allow("e");
        limiter.allow("f");
        clock.advance(Duration.ofSeconds(60));
        limiter.allow("e"); // e is in use, d and f are full
        clock.advance(Duration.ZERO);
        limiter.allow("g");
        assertTrue(limiter.size() <= 3);
    }

    @Test
    void manyThreadsTakeExactlyTheBurst() throws Exception {
        RateLimiter limiter = new RateLimiter(100, clock);
        AtomicInteger allowed = new AtomicInteger();
        ExecutorService pool = Executors.newFixedThreadPool(16);
        try {
            List<Future<?>> done = new ArrayList<>();
            for (int i = 0; i < 400; i++) {
                done.add(pool.submit(() -> {
                    if (limiter.allow("k").allowed()) {
                        allowed.incrementAndGet();
                    }
                }));
            }
            for (Future<?> f : done) {
                f.get();
            }
        } finally {
            pool.shutdownNow();
        }
        assertEquals(100, allowed.get());
    }

    @Test
    void aLimitBelowOneIsRefused() {
        assertThrows(IllegalArgumentException.class, () -> new RateLimiter(0, clock));
    }
}
