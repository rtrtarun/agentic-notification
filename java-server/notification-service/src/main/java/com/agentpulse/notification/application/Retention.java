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
 * Deletes events older than the retention period, once at start and then hourly, as the Go service does. It runs
 * on its own thread and never on a request, so it cannot delay a delivery.
 */
public final class Retention {
    private static final Logger LOG = LoggerFactory.getLogger(Retention.class);
    static final Duration INTERVAL = Duration.ofHours(1);

    private final EventPurger purger;
    private final Duration retention;
    private final Clock clock;
    private final Duration interval;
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

    public synchronized void start() {
        if (purger == null || retention.isZero() || retention.isNegative() || executor != null) {
            return;
        }
        executor = Executors.newSingleThreadScheduledExecutor(r -> {
            Thread t = new Thread(r, "event-retention");
            t.setDaemon(true);
            return t;
        });
        executor.scheduleWithFixedDelay(this::runOnce, 0, interval.toMillis(), TimeUnit.MILLISECONDS);
    }

    /** One purge; a failure is logged and never stops the schedule. */
    void runOnce() {
        try {
            long deleted = purger.deleteOlderThan(clock.instant().minus(retention));
            if (deleted > 0) {
                LOG.info("purged expired events deleted={} retention={}", deleted, retention);
            }
        } catch (RuntimeException e) {
            String cause = e.getCause() == null ? "" : e.getCause().getMessage();
            LOG.error("event retention purge failed error={} cause={}", e.getMessage(), cause);
        }
    }

    public synchronized void stop() {
        if (executor != null) {
            executor.shutdownNow();
            executor = null;
        }
    }
}
