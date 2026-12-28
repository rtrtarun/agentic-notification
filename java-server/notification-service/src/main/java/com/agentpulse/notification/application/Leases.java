package com.agentpulse.notification.application;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.security.SecureRandom;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.HashMap;
import java.util.HexFormat;
import java.util.Map;
import java.util.Optional;

/**
 * Lets only one replica of the two services run a scheduled job on one database. The other replicas skip the job.
 * The names and rules are the same as in the Go package {@code pkg/schedule}. No critical event goes through here.
 */
public interface Leases {
    /** The lease of the workspace digest, scheduled or made on request. */
    String DIGEST_WORKSPACE = "digest:workspace";
    /** The lease of the scheduled learning run. */
    String LEARNING_TRAIN = "learning:train";
    /** The lease of the event retention purge. */
    String RETENTION = "retention";

    /**
     * Gives the lease {@code name} to {@code holder} for {@code ttl} and records the start of a run. It returns false
     * if a lease is still active, or if the last run started less than {@code minGap} ago.
     */
    boolean acquire(String name, String holder, Duration ttl, Duration minGap);

    /** Ends the lease of the holder. It does nothing if the holder does not have the lease. */
    void release(String name, String holder);

    /**
     * Gets the lease {@code name} for a new holder. If there is a result, run the job and then run the result. The
     * result releases the lease and does not throw. Without a release, the lease ends after {@code ttl}.
     */
    static Optional<Runnable> take(Leases leases, String name, Duration ttl, Duration minGap) {
        byte[] b = new byte[12];
        Holder.RANDOM.nextBytes(b);
        String holder = HexFormat.of().formatHex(b);
        if (!leases.acquire(name, holder, ttl, minGap)) {
            return Optional.empty();
        }
        return Optional.of(() -> {
            try {
                leases.release(name, holder);
            } catch (RuntimeException e) {
                Holder.LOG.warn("releasing a schedule lease failed; it ends by itself lease={} error={}", name, e.getMessage());
            }
        });
    }

    /**
     * Gives the time between two reads of a lease: one tenth of the interval, and one minute at most. Thus a read
     * that is a little early does not lose a full interval.
     */
    static Duration pollEvery(Duration interval) {
        Duration poll = interval.dividedBy(10);
        if (poll.compareTo(Duration.ofMinutes(1)) > 0) {
            return Duration.ofMinutes(1);
        }
        return poll.toMillis() < 1 ? Duration.ofMillis(1) : poll;
    }

    /** Holds the constants of the helper methods, because an interface cannot have private fields. */
    final class Holder {
        private static final SecureRandom RANDOM = new SecureRandom();
        private static final Logger LOG = LoggerFactory.getLogger(Leases.class);

        private Holder() {}
    }

    /** The leases of one process. The service uses them without a database, and tests use them. */
    final class Memory implements Leases {
        private record Lease(String holder, Instant until, Instant lastRun) {}

        private final Map<String, Lease> leases = new HashMap<>();
        private final Clock clock;

        public Memory(Clock clock) {
            this.clock = clock;
        }

        @Override
        public synchronized boolean acquire(String name, String holder, Duration ttl, Duration minGap) {
            Instant now = clock.instant();
            Lease l = leases.get(name);
            if (l != null && (l.until().isAfter(now) || l.lastRun().isAfter(now.minus(minGap)))) {
                return false;
            }
            leases.put(name, new Lease(holder, now.plus(ttl), now));
            return true;
        }

        @Override
        public synchronized void release(String name, String holder) {
            Lease l = leases.get(name);
            if (l != null && l.holder().equals(holder)) {
                leases.put(name, new Lease("", clock.instant(), l.lastRun()));
            }
        }
    }
}
