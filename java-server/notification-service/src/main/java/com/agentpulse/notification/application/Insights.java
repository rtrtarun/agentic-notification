package com.agentpulse.notification.application;

import com.agentpulse.notification.application.InboxItems.Item;
import com.agentpulse.notification.application.InboxItems.TrailRow;
import com.agentpulse.notification.application.Ports.EventRepository;
import com.agentpulse.notification.application.Ports.InboxStateReader;
import com.agentpulse.notification.domain.Level;
import com.agentpulse.notification.domain.Outcome;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/**
 * The notification history as numbers and a timeline, ported from the Go {@code insights} package with the same
 * arithmetic and ordering. It only reads.
 */
public final class Insights {
    /** How many recent events the numbers are computed from, as in Go (finding F10, milestone 43). */
    private static final int EVENT_WINDOW = 1000;
    private static final int TOP = 5;
    private static final int DEFAULT_ACTIVITY_LIMIT = 50;
    private static final int MAX_ACTIVITY_LIMIT = 200;

    public static final String KIND_RECEIVED = "received";
    public static final String KIND_ACTION = "action";

    /** How far back analytics look. */
    public enum Range {
        DAY("24h", Duration.ofHours(24), 24),
        WEEK("7d", Duration.ofDays(7), 7),
        MONTH("30d", Duration.ofDays(30), 30);

        private final String label;
        private final Duration span;
        private final int buckets;

        Range(String label, Duration span, int buckets) {
            this.label = label;
            this.span = span;
            this.buckets = buckets;
        }

        public String label() {
            return label;
        }
    }

    /** Notifications in the range by level and by what the pipeline did. */
    public record Totals(int events, int critical, int high, int normal, int low, int delivered, int held,
                         int suppressed, int merged, int recorded, int unread) {}

    /** One step of the time series. */
    public record Bucket(Instant start, int critical, int high, int normal, int low) {}

    /** A name with a count, for the top lists. */
    public record Ranked(String name, int count) {}

    /**
     * How much interruption was avoided and how people responded. {@code medianReadSeconds} is null when nothing was
     * read.
     */
    public record Attention(int interruptions, int heldBack, double heldBackPercent, int readCount,
                            Long medianReadSeconds, int acknowledged, int resolved, int openCritical) {}

    /** The full answer for one range. */
    public record Analytics(Range range, Instant from, Instant to, long bucketSeconds, Totals totals,
                            Attention attention, List<Bucket> series, List<Ranked> topSources,
                            List<Ranked> topRepositories, List<Ranked> topEvents) {}

    /** One line of the activity timeline. {@code step}, {@code detail}, {@code outcome} and {@code reason} may be empty. */
    public record Entry(Instant at, String kind, String step, String detail, String eventId, String source,
                        String eventType, String repository, String priority, String outcome, String reason) {}

    /** A query value that is not allowed; the message is the answer's error text. */
    public static final class InvalidQueryException extends RuntimeException {
        InvalidQueryException(String message) {
            super(message);
        }
    }

    /** Reads the events of the console workspace and their state. */
    public static final class Service {
        private final EventRepository events;
        private final InboxStateReader states;
        private final Clock clock;

        public Service(EventRepository events, InboxStateReader states, Clock clock) {
            this.events = events;
            this.states = states;
            this.clock = clock;
        }

        /** The numbers for the range that ends now. */
        public Analytics analytics(Range range) {
            List<Item> items = items();
            return analyze(items, clock.instant(), range);
        }

        /** Arrivals and people's actions in one newest-first timeline. */
        public List<Entry> activity(int limit) {
            return buildActivity(items(), states.recentTrail(limit), limit);
        }

        private List<Item> items() {
            return InboxItems.items(events.listRecent(EVENT_WINDOW), states.all());
        }
    }

    private Insights() {}

    /** Validates a range. An empty value means 7d. */
    public static Range parseRange(String value) {
        if (value.isEmpty()) {
            return Range.WEEK;
        }
        for (Range r : Range.values()) {
            if (r.label.equals(value)) {
                return r;
            }
        }
        throw new InvalidQueryException("range must be 24h, 7d or 30d");
    }

    /** Validates the feed size. Zero means the default. */
    public static int parseLimit(long limit) {
        if (limit == 0) {
            return DEFAULT_ACTIVITY_LIMIT;
        }
        if (limit < 0 || limit > MAX_ACTIVITY_LIMIT) {
            throw new InvalidQueryException("limit must be between 1 and " + MAX_ACTIVITY_LIMIT);
        }
        return (int) limit;
    }

    /** The pure computation behind {@link Service#analytics}. */
    public static Analytics analyze(List<Item> items, Instant now, Range range) {
        Instant from = now.minus(range.span);
        Duration width = range.span.dividedBy(range.buckets);
        Counts total = new Counts();
        Counts[] series = new Counts[range.buckets];
        for (int i = 0; i < series.length; i++) {
            series[i] = new Counts();
        }
        Map<String, Integer> sources = new HashMap<>();
        Map<String, Integer> repositories = new HashMap<>();
        Map<String, Integer> types = new HashMap<>();
        List<Long> readSeconds = new ArrayList<>();
        int events = 0;
        int delivered = 0;
        int held = 0;
        int suppressed = 0;
        int merged = 0;
        int recorded = 0;
        int unread = 0;
        int acknowledged = 0;
        int resolved = 0;
        int openCritical = 0;

        for (Item it : items) {
            if (it.createdAt().isBefore(from) || it.createdAt().isAfter(now)) {
                continue;
            }
            events++;
            total.add(it.priority());
            switch (it.outcome()) {
                case Outcome.DELIVERED -> delivered++;
                case Outcome.HELD -> held++;
                case Outcome.SUPPRESSED -> suppressed++;
                case Outcome.MERGED -> merged++;
                default -> recorded++;
            }
            if (!it.read()) {
                unread++;
            }
            long index = Duration.between(from, it.createdAt()).dividedBy(width);
            series[(int) Math.min(index, range.buckets - 1L)].add(it.priority());

            sources.merge(it.source(), 1, Integer::sum);
            if (!it.repository().isEmpty()) {
                repositories.merge(it.repository(), 1, Integer::sum);
            }
            types.merge(it.eventType(), 1, Integer::sum);

            if (it.readAt() != null && !it.readAt().isBefore(it.createdAt())) {
                readSeconds.add(Duration.between(it.createdAt(), it.readAt()).getSeconds());
            }
            if (it.acknowledgedAt() != null) {
                acknowledged++;
            }
            if (it.resolvedAt() != null) {
                resolved++;
            }
            if (Level.CRITICAL.equals(it.priority()) && it.acknowledgedAt() == null && it.resolvedAt() == null) {
                openCritical++;
            }
        }

        int heldBack = events - delivered;
        double percent = events > 0 ? heldBack * 100.0 / events : 0;
        Collections.sort(readSeconds);
        Long median = readSeconds.isEmpty() ? null : readSeconds.get(readSeconds.size() / 2);

        List<Bucket> buckets = new ArrayList<>(series.length);
        for (int i = 0; i < series.length; i++) {
            Counts c = series[i];
            buckets.add(new Bucket(from.plus(width.multipliedBy(i)), c.critical, c.high, c.normal, c.low));
        }
        return new Analytics(range, from, now, width.getSeconds(),
                new Totals(events, total.critical, total.high, total.normal, total.low, delivered, held, suppressed,
                        merged, recorded, unread),
                new Attention(delivered, heldBack, percent, readSeconds.size(), median, acknowledged, resolved,
                        openCritical),
                buckets, top(sources), top(repositories), top(types));
    }

    /** Counts by level; a level it does not know counts as low, as in Go. */
    private static final class Counts {
        private int critical;
        private int high;
        private int normal;
        private int low;

        private void add(String level) {
            switch (level) {
                case Level.CRITICAL -> critical++;
                case Level.HIGH -> high++;
                case Level.NORMAL -> normal++;
                default -> low++;
            }
        }
    }

    /** The first five names by count; equal counts are ordered by name, so the order is stable. */
    private static List<Ranked> top(Map<String, Integer> counts) {
        return counts.entrySet().stream()
                .map(e -> new Ranked(e.getKey(), e.getValue()))
                .sorted(Comparator.comparingInt(Ranked::count).reversed()
                        .thenComparing(Ranked::name, InboxItems::byteOrder))
                .limit(TOP)
                .toList();
    }

    /**
     * The pure merge behind {@link Service#activity}. An action on a notification that is not visible any more is left
     * out. At equal times arrivals come before actions, each in the order given.
     */
    public static List<Entry> buildActivity(List<Item> items, List<TrailRow> actions, int limit) {
        Map<String, Item> byId = new HashMap<>();
        List<Entry> entries = new ArrayList<>(items.size() + actions.size());
        for (Item it : items) {
            byId.put(it.id(), it);
            String reason = it.decisionState() == null ? "" : it.decisionState().getReason();
            entries.add(entry(it, it.createdAt(), KIND_RECEIVED, "", "", it.outcome(), reason));
        }
        for (TrailRow a : actions) {
            Item it = byId.get(a.eventId());
            if (it != null) {
                entries.add(entry(it, a.at(), KIND_ACTION, a.step(), a.detail(), "", ""));
            }
        }
        entries.sort(Comparator.comparing(Entry::at).reversed()); // a stable sort
        return limit > 0 && entries.size() > limit ? List.copyOf(entries.subList(0, limit)) : entries;
    }

    private static Entry entry(Item it, Instant at, String kind, String step, String detail, String outcome,
                               String reason) {
        return new Entry(at, kind, step, detail, it.id(), it.source(), it.eventType(), it.repository(), it.priority(),
                outcome, reason);
    }
}
