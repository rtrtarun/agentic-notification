package com.agentpulse.notification.application;

import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.time.Duration;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import java.util.function.BooleanSupplier;

/**
 * Reloads cached configuration every interval, so a change made through another replica applies here (milestone
 * 48c). Each reload has its own thread, so a slow one does not stop the others.
 */
public final class ConfigRefresh {
    private static final Logger LOG = LoggerFactory.getLogger(ConfigRefresh.class);

    private final Duration every;
    private final Map<String, BooleanSupplier> reloads;
    private ScheduledExecutorService executor;

    /**
     * @param every   the interval; zero turns the reload off
     * @param reloads each cache's name and its reload, which answers whether something changed
     */
    public ConfigRefresh(Duration every, Map<String, BooleanSupplier> reloads) {
        this.every = every;
        this.reloads = Map.copyOf(reloads);
    }

    /** Starts the reloads. */
    public synchronized void start() {
        if (executor != null || every.isZero() || every.isNegative() || reloads.isEmpty()) {
            return;
        }
        executor = Executors.newScheduledThreadPool(reloads.size(), r -> {
            Thread t = new Thread(r, "config-refresh");
            t.setDaemon(true);
            return t;
        });
        reloads.forEach((name, reload) -> executor.scheduleWithFixedDelay(() -> run(name, reload),
                every.toMillis(), every.toMillis(), TimeUnit.MILLISECONDS));
    }

    /** Stops the reloads. */
    public synchronized void stop() {
        if (executor != null) {
            executor.shutdownNow();
            executor = null;
        }
    }

    private static void run(String name, BooleanSupplier reload) {
        try {
            if (reload.getAsBoolean()) {
                LOG.info("configuration reloaded cache={}", name);
            }
        } catch (RulesService.SuspectRulesException e) {
            // The rules service already warned, one time for each different stored list.
        } catch (RuntimeException e) {
            // An exception must not leave this method: the executor would stop the schedule.
            LOG.warn("reloading failed; keeping the last good set cache={} error={}", name, e.getMessage());
        }
    }
}
