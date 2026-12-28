package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Ports.EventPurger;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.time.Clock;
import java.time.Duration;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;

/**
 * Deletes events that are older than the retention period, at start and then each hour, as the Go service does.
 * Only one replica of all that share the lease purges in each hour. It runs on its own thread and not in a request.
 * Thus it cannot delay a delivery.
 */
public final class Retention {
    private static final Logger LOG = LoggerFactory.getLogger(Retention.class);
    static final Duration INTERVAL = Duration.ofHours(1);
    /** This time is longer than a purge. It applies only if a replica stops during a purge. */
    private static final Duration LEASE = Duration.ofMinutes(30);

    private final EventPurger purger;
    private final Duration retention;
    private final Clock clock;
    private final Duration interval;
    private Leases leases = new Leases.Memory(Clock.systemUTC());
    private ScheduledExecutorService executor;

    /** A null {@code purger} (the memory store) or a zero {@code retention} turns retention off. */
    public Retention(EventPurger purger, Duration retention, Clock clock) {
        this(purger, retention, clock, INTERVAL);
    }

    Retention(EventPurger purger, Duration retention, Clock clock, Duration interval) {
        this.purger = purger;
        this.retention = retention;
        this.clock = clock;
        this.interval = interval;
    }

    /** Shares the retention lease with other replicas. Then only one replica purges in each interval. */
    public Retention withLeases(Leases leases) {
        this.leases = leases;
        return this;
    }

    public synchronized void start() {
        if (purger == null || retention.isZero() || retention.isNegative() || executor != null) {
            return;
        }
        executor = Executors.newSingleThreadScheduledExecutor(r -> {
            Thread t = new Thread(r, "event-retention");
            t.setDaemon(true);
            return t;
        });
        executor.scheduleWithFixedDelay(this::runOnce, 0, Leases.pollEvery(interval).toMillis(), TimeUnit.MILLISECONDS);
    }

    /** Purges one time if the interval is over and the lease is free. A failure goes to the log only. */
    void runOnce() {
        Runnable release;
        try {
            release = Leases.take(leases, Leases.RETENTION, LEASE, interval).orElse(null);
        } catch (RuntimeException e) {
            LOG.error("event retention purge skipped error={}", e.getMessage());
            return;
        }
        if (release == null) {
            return;
        }
        try {
            long deleted = purger.deleteOlderThan(clock.instant().minus(retention));
            if (deleted > 0) {
                LOG.info("purged expired events deleted={} retention={}", deleted, retention);
            }
        } catch (RuntimeException e) {
            String cause = e.getCause() == null ? "" : e.getCause().getMessage();
            LOG.error("event retention purge failed error={} cause={}", e.getMessage(), cause);
        } finally {
            release.run();
        }
    }

    public synchronized void stop() {
        if (executor != null) {
            executor.shutdownNow();
            executor = null;
        }
    }
}
