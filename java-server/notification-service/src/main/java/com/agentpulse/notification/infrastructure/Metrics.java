package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Ports.Recorder;

import java.math.BigDecimal;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentSkipListMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.FutureTask;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.LongAdder;
import java.util.function.BooleanSupplier;
import java.util.function.Supplier;

/**
 * Counts what the service did and renders it in the Prometheus text format, with no client library. The names, help
 * texts, labels, buckets and order are those of Go's {@code pkg/metrics}; every name is in {@code docs/metrics.md}.
 * Every label value comes from a closed set. Counting is a lock-free add after a decision, and nothing reads a count
 * to make one.
 */
public final class Metrics implements Recorder {
    /** How long a scrape waits for the one gauge that does I/O. */
    static final Duration GAUGE_TIMEOUT = Duration.ofSeconds(2);

    /** Upper bounds in seconds, with their exact label text (never {@code Double.toString}). */
    private static final double[] BUCKETS = {0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30};
    private static final String[] BUCKET_LABELS = {"0.005", "0.01", "0.025", "0.05", "0.1", "0.25", "0.5", "1",
            "2.5", "5", "10", "30"};
    private static final double NANOS_PER_SECOND = 1e9;

    private static final String OTHER = "other";
    private static final String NONE_STATUS = "none";
    private static final List<String> CLASSES = List.of("background", "critical", "standard");
    private static final List<String> STATUSES = List.of("budget_exceeded", "delayed", "digest", "merged", NONE_STATUS,
            "queued", "sent");
    private static final List<String> BUDGET_RESULTS = List.of("allowed", "exceeded", "unavailable");
    private static final List<String> INLINE_RESULTS = List.of("failed", "sent");
    private static final List<String> CHANNELS = List.of("email", OTHER, "slack", "sms", "teams");
    private static final List<String> JOB_RESULTS = List.of("dead", "retry", "sent");
    private static final List<String> QUEUE_STATUSES = List.of("dead", "pending", "sending");

    /** A rendered scrape. {@code gaugeError} is empty, or why the queue gauge was left out. */
    public record Scrape(String text, String gaugeError) {}

    /** A counter over closed label sets: its series are built once, so counting is one atomic add. */
    private static final class Vector {
        private final Map<String, LongAdder> series = new LinkedHashMap<>();

        /** One label. */
        Vector(String name, List<String> values) {
            values.forEach(v -> series.put("{" + name + "=\"" + v + "\"}", new LongAdder()));
        }

        /** Two labels. */
        Vector(String first, List<String> firstValues, String second, List<String> secondValues) {
            for (String a : firstValues) {
                for (String b : secondValues) {
                    series.put("{" + first + "=\"" + a + "\"," + second + "=\"" + b + "\"}", new LongAdder());
                }
            }
        }

        /** No label. */
        Vector() {
            series.put("", new LongAdder());
        }

        /** Counts on the series with this label text; a value outside the closed sets counts nothing. */
        void add(String labels, long n) {
            LongAdder adder = series.get(labels);
            if (adder != null) {
                adder.add(n);
            }
        }

        void write(StringBuilder out, String name, String help) {
            header(out, name, help, "counter");
            series.forEach((labels, n) -> line(out, name + labels, n.sum()));
        }
    }

    /** One route and status class. The last bucket holds what is slower than every bound. */
    private static final class Route {
        private final LongAdder[] buckets = new LongAdder[BUCKETS.length + 1];
        private final LongAdder nanos = new LongAdder();

        Route() {
            for (int i = 0; i < buckets.length; i++) {
                buckets[i] = new LongAdder();
            }
        }
    }

    private final LongAdder notifications = new LongAdder();
    private final LongAdder callbacksDead = new LongAdder();
    /** Keyed by route, a space, then status class: the space sorts before every path character, as Go sorts. */
    private final Map<String, Route> routes = new ConcurrentSkipListMap<>();
    private final Vector decisions = new Vector("class", CLASSES, "status", STATUSES);
    private final Vector budgetChecks = new Vector("result", BUDGET_RESULTS);
    private final Vector digests = new Vector();
    private final Vector digestEvents = new Vector();
    private final Vector inline = new Vector("result", INLINE_RESULTS);
    private final Vector jobs = new Vector("channel", CHANNELS, "result", JOB_RESULTS);
    private final Vector capped = new Vector("channel", CHANNELS);
    /** Held while a read of the queue runs, so scrapes never stack reads that the pipeline needs connections for. */
    private final AtomicBoolean readingDepth = new AtomicBoolean();
    private final Duration gaugeTimeout;
    private volatile Supplier<Map<String, Integer>> queueDepth;
    private volatile Supplier<long[]> spanStats;
    private volatile BooleanSupplier rulesRefused;

    public Metrics() {
        this(GAUGE_TIMEOUT);
    }

    /** Metrics whose scrape waits at most {@code gaugeTimeout} for the queue gauge. */
    public Metrics(Duration gaugeTimeout) {
        this.gaugeTimeout = gaugeTimeout;
    }

    /** Makes {@code delivery_queue_jobs} read the queue through {@code depth} at every scrape. */
    public Metrics withQueueDepth(Supplier<Map<String, Integer>> depth) {
        this.queueDepth = depth;
        return this;
    }

    /** Reads the span exporter's {sent, dropped, failed} at every scrape. Without it they are zero. */
    public Metrics withSpanStats(Supplier<long[]> stats) {
        this.spanStats = stats;
        return this;
    }

    /** Makes {@code rules_stored_list_refused} read {@code refused} at every scrape. Without it the gauge is 0. */
    public Metrics withRulesRefused(BooleanSupplier refused) {
        this.rulesRefused = refused;
        return this;
    }

    /** Records one finished request. {@code route} is a route label, never a raw path. */
    public void observeRequest(String route, int status, long durationNanos) {
        Route r = routes.computeIfAbsent(route + " " + status / 100 + "xx", k -> new Route());
        double seconds = durationNanos / NANOS_PER_SECOND;
        int bucket = 0;
        while (bucket < BUCKETS.length && seconds > BUCKETS[bucket]) {
            bucket++;
        }
        r.buckets[bucket].increment();
        r.nanos.add(durationNanos);
    }

    @Override
    public void notificationAccepted() {
        notifications.increment();
    }

    /** This service sends no tenant callbacks, so the count stays zero. The line keeps the text the same as Go's. */
    void callbackDead() {
        callbacksDead.increment();
    }

    @Override
    public void decided(String attentionClass, String status) {
        String known = STATUSES.contains(status) ? status : NONE_STATUS;
        decisions.add("{class=\"" + attentionClass + "\",status=\"" + known + "\"}", 1);
    }

    @Override
    public void budgetChecked(String result) {
        budgetChecks.add("{result=\"" + result + "\"}", 1);
    }

    @Override
    public void inlineDelivered(boolean ok) {
        inline.add("{result=\"" + (ok ? "sent" : "failed") + "\"}", 1);
    }

    @Override
    public void digestStored(int events) {
        digests.add("", 1);
        digestEvents.add("", events);
    }

    @Override
    public void deliveryAttempted(String channel, String result) {
        jobs.add("{channel=\"" + channel(channel) + "\",result=\"" + result + "\"}", 1);
    }

    @Override
    public void deliveryCapped(String channel) {
        capped.add("{channel=\"" + channel(channel) + "\"}", 1);
    }

    private static String channel(String channel) {
        return channel != null && CHANNELS.contains(channel) ? channel : OTHER;
    }

    /** Renders every metric. A queue that cannot be read leaves out only its gauge. */
    public Scrape scrape() {
        StringBuilder out = new StringBuilder(8192);
        header(out, "notifications_accepted_total", "Notifications accepted by /notify.", "counter");
        line(out, "notifications_accepted_total", notifications.sum());
        header(out, "callbacks_dead_total", "Tenant callbacks that used every attempt or were refused for good.", "counter");
        line(out, "callbacks_dead_total", callbacksDead.sum());
        writeRequests(out);
        decisions.write(out, "attention_decisions_total", "Decisions returned at ingest, by attention class and status.");
        budgetChecks.write(out, "attention_budget_checks_total", "Consultations of the attention budget, by result.");
        digests.write(out, "attention_digests_total", "Digests stored.");
        digestEvents.write(out, "attention_digest_events_total", "Events covered by stored digests.");
        inline.write(out, "delivery_inline_total", "Inline deliveries of critical events, by result.");
        jobs.write(out, "delivery_jobs_total", "Finished dispatcher attempts, by channel and result.");
        capped.write(out, "delivery_capped_total", "Jobs dead-lettered by the daily cap, by channel.");

        BooleanSupplier refused = rulesRefused;
        header(out, "rules_stored_list_refused", "1 while the last check refused the stored rules, else 0.", "gauge");
        line(out, "rules_stored_list_refused", refused != null && refused.getAsBoolean() ? 1 : 0);

        Supplier<long[]> stats = spanStats;
        long[] spans = stats == null ? new long[] {0, 0, 0} : stats.get();
        header(out, "span_export_spans_total", "Spans of the span exporter, by result.", "counter");
        line(out, "span_export_spans_total{result=\"dropped\"}", spans[1]);
        line(out, "span_export_spans_total{result=\"failed\"}", spans[2]);
        line(out, "span_export_spans_total{result=\"sent\"}", spans[0]);

        String gaugeError = writeQueueDepth(out);
        return new Scrape(out.toString(), gaugeError);
    }

    private void writeRequests(StringBuilder out) {
        // One copy of the counts, so the histogram lines agree with each other while requests keep arriving.
        Map<String, long[]> counts = new LinkedHashMap<>();
        Map<String, Long> nanos = new LinkedHashMap<>();
        routes.forEach((key, r) -> {
            int space = key.indexOf(' ');
            String labels = "route=\"" + key.substring(0, space) + "\",code=\"" + key.substring(space + 1) + "\"";
            long[] cumulative = new long[r.buckets.length];
            long total = 0;
            for (int i = 0; i < cumulative.length; i++) {
                total += r.buckets[i].sum();
                cumulative[i] = total;
            }
            counts.put(labels, cumulative);
            nanos.put(labels, r.nanos.sum());
        });

        header(out, "http_requests_total", "HTTP requests by route and status class.", "counter");
        counts.forEach((labels, c) -> line(out, "http_requests_total{" + labels + "}", c[BUCKETS.length]));
        header(out, "http_request_duration_seconds", "HTTP request latency.", "histogram");
        counts.forEach((labels, c) -> {
            for (int i = 0; i < BUCKETS.length; i++) {
                line(out, "http_request_duration_seconds_bucket{" + labels + ",le=\"" + BUCKET_LABELS[i] + "\"}", c[i]);
            }
            line(out, "http_request_duration_seconds_bucket{" + labels + ",le=\"+Inf\"}", c[BUCKETS.length]);
            out.append("http_request_duration_seconds_sum{").append(labels).append("} ")
                    .append(seconds(nanos.get(labels))).append('\n');
            line(out, "http_request_duration_seconds_count{" + labels + "}", c[BUCKETS.length]);
        });
    }

    /** Seconds in plain decimal notation: no exponent and no trailing zeros. */
    private static String seconds(long nanos) {
        return BigDecimal.valueOf(nanos / NANOS_PER_SECOND).stripTrailingZeros().toPlainString();
    }

    /** Writes the queue gauge, or returns why it could not be read. */
    private String writeQueueDepth(StringBuilder out) {
        Supplier<Map<String, Integer>> source = queueDepth;
        if (source == null || !readingDepth.compareAndSet(false, true)) {
            return "";
        }
        // Its own thread, so the bound covers the wait for a database connection as well as the query.
        FutureTask<Map<String, Integer>> read = new FutureTask<>(() -> {
            try {
                return source.get();
            } finally {
                readingDepth.set(false);
            }
        });
        Thread reader = new Thread(read, "metrics-queue-depth");
        reader.setDaemon(true);
        reader.start();
        Map<String, Integer> depth;
        try {
            depth = read.get(gaugeTimeout.toMillis(), TimeUnit.MILLISECONDS);
        } catch (TimeoutException e) {
            return "read delivery queue depth: timed out";
        } catch (ExecutionException e) {
            return "read delivery queue depth: " + e.getCause().getMessage();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return "read delivery queue depth: interrupted";
        }
        header(out, "delivery_queue_jobs", "Unfinished and dead delivery jobs in the queue, by status.", "gauge");
        for (String status : QUEUE_STATUSES) {
            line(out, "delivery_queue_jobs{status=\"" + status + "\"}", depth.getOrDefault(status, 0));
        }
        return "";
    }

    private static void header(StringBuilder out, String name, String help, String type) {
        out.append("# HELP ").append(name).append(' ').append(help).append('\n')
                .append("# TYPE ").append(name).append(' ').append(type).append('\n');
    }

    private static void line(StringBuilder out, String series, long value) {
        out.append(series).append(' ').append(value).append('\n');
    }
}
