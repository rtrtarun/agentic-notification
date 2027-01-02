package com.agentpulse.notification.application;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.time.Duration;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;

/**
 * Deletes the account link tokens that were used or expired more than a week ago, at start and then each hour, as the
 * Go retention loop does. Each replica runs it, with no lease, as in Go. It runs on its own thread and not in a
 * request. Thus it cannot delay a delivery. It does not depend on the event retention setting.
 */
public final class TokenPurge {
    private static final Logger LOG = LoggerFactory.getLogger(TokenPurge.class);
    /** The time between two purges, the same as the Go retention loop. */
    static final Duration INTERVAL = Duration.ofHours(1);

    private final Runnable purge;
    private final Duration interval;
    private ScheduledExecutorService executor;

    public TokenPurge(Accounts.Service accounts) {
        this(accounts::purgeTokens, INTERVAL);
    }

    TokenPurge(Runnable purge, Duration interval) {
        this.purge = purge;
        this.interval = interval;
    }

    public synchronized void start() {
        if (executor != null) {
            return;
        }
        executor = Executors.newSingleThreadScheduledExecutor(r -> {
            Thread t = new Thread(r, "account-token-purge");
            t.setDaemon(true);
            return t;
        });
        executor.scheduleWithFixedDelay(this::runOnce, 0, interval.toMillis(), TimeUnit.MILLISECONDS);
    }

    /** Purges one time. A failure goes to the log only, as the class of the error: its message can quote a token hash. */
    void runOnce() {
        try {
            purge.run();
        } catch (RuntimeException e) {
            LOG.error("account token purge failed error={}", e.getClass().getSimpleName());
        }
    }

    public synchronized void stop() {
        if (executor != null) {
            executor.shutdownNow();
            executor = null;
        }
    }
}
