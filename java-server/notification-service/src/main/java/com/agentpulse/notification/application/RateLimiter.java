package com.agentpulse.notification.application;

import java.time.Clock;
import java.time.Instant;
import java.util.HashMap;
import java.util.Map;

/**
 * Limits how often one caller can use one group of inbound routes. It has the same rules as the Go package
 * {@code pkg/ratelimit}: one token bucket for each key, which holds one minute of requests and refills
 * continuously. The buckets are in this process. With several replicas, each replica keeps its own count.
 *
 * <p>One lock guards the map of buckets. The work under the lock is short and does no I/O.
 */
public final class RateLimiter {
    /** The most buckets in memory. It bounds memory when there are very many callers. */
    public static final int MAX_BUCKETS = 10_000;
    private static final long NANOS_PER_SECOND = 1_000_000_000L;
    private static final long NANOS_PER_MINUTE = 60 * NANOS_PER_SECOND;
    /** The shortest time between two reported refusals of one key. */
    private static final long REPORT_EVERY = NANOS_PER_MINUTE;

    /** The answer for one request. {@code retryAfterSeconds} is 0 when the request is allowed. */
    public record Result(boolean allowed, long retryAfterSeconds, boolean report) {
    }

    /** One bucket, kept as the time at which it is full again. Whole numbers do not drift. */
    private static final class Bucket {
        long fullAt = Long.MIN_VALUE;
        long reportedAt;
        boolean reported;
    }

    private final long step; // the time that refills one token
    private final long window; // the time that refills an empty bucket
    private final int max;
    private final Clock clock;
    private final Map<String, Bucket> buckets = new HashMap<>();

    /** Allows {@code perMinute} requests each minute for each key. {@code perMinute} must be more than 0. */
    public RateLimiter(int perMinute, Clock clock) {
        this(perMinute, clock, MAX_BUCKETS);
    }

    RateLimiter(int perMinute, Clock clock, int maxBuckets) {
        if (perMinute < 1) {
            throw new IllegalArgumentException("perMinute must be more than 0");
        }
        this.step = NANOS_PER_MINUTE / perMinute;
        this.window = step * perMinute;
        this.max = maxBuckets;
        this.clock = clock;
    }

    /** Takes one token of {@code key}. A refused request takes no token. */
    public synchronized Result allow(String key) {
        long now = nanos(clock.instant());
        Bucket b = buckets.get(key);
        if (b == null) {
            makeRoom(now);
            b = new Bucket();
            buckets.put(key, b);
        }
        if (b.fullAt < now) {
            b.fullAt = now;
        }
        long next = b.fullAt + step;
        long wait = next - now - window;
        if (wait > 0) {
            boolean report = false;
            if (!b.reported || now - b.reportedAt >= REPORT_EVERY) {
                b.reportedAt = now;
                b.reported = true;
                report = true;
            }
            return new Result(false, (wait + NANOS_PER_SECOND - 1) / NANOS_PER_SECOND, report);
        }
        b.fullAt = next;
        return new Result(true, 0, false);
    }

    /**
     * Keeps the number of buckets under the cap before a new one is added. A full bucket is the same as no
     * bucket, so those go first. If that is not enough, every bucket goes.
     */
    private void makeRoom(long now) {
        if (buckets.size() < max) {
            return;
        }
        buckets.values().removeIf(b -> b.fullAt <= now);
        if (buckets.size() >= max) {
            buckets.clear();
        }
    }

    /** The number of buckets in memory. It is for tests. */
    synchronized int size() {
        return buckets.size();
    }

    private static long nanos(Instant t) {
        return t.getEpochSecond() * NANOS_PER_SECOND + t.getNano();
    }
}
