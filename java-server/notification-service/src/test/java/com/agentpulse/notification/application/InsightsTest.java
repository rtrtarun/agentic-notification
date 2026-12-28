package com.agentpulse.notification.application;

import com.agentpulse.notification.application.InboxItems.Item;
import com.agentpulse.notification.application.InboxItems.State;
import com.agentpulse.notification.application.InboxItems.TrailRow;
import com.agentpulse.notification.domain.Attention;
import com.agentpulse.notification.domain.DecisionState;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Level;
import com.agentpulse.notification.domain.Outcome;
import com.agentpulse.notification.domain.Status;
import org.junit.jupiter.api.Test;

import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;

/** The cases of the Go {@code insights_test} and the level and outcome cases of the Go inbox tests. */
class InsightsTest {
    private static final Instant NOW = Instant.parse("2026-06-10T12:00:00Z");

    private static Item item(String id, Duration age, String level, String outcome) {
        return item(id, "acme/api", age, level, outcome, null, null);
    }

    private static Item item(String id, String repository, Duration age, String level, String outcome, Instant readAt,
                             Instant acknowledgedAt) {
        Instant at = NOW.minus(age);
        return new Item(id, "github", "push", repository, Attention.STANDARD, level, outcome, null, "", "", 0, at, at,
                readAt, null, acknowledgedAt, null, null, "");
    }

    private static Event event(String id, String attentionClass, String status) {
        Event e = new Event(id, "github", "push", "acme/api", Map.of());
        e.setAttentionClass(attentionClass);
        e.setCreatedAt(NOW);
        if (status != null) {
            DecisionState d = new DecisionState("why", "rule");
            d.setStatus(status);
            e.setDecisionState(d);
        }
        return e;
    }

    private static State override(String level) {
        return new State("a", null, null, null, null, null, null, level, NOW);
    }

    @Test
    void parsesARange() {
        assertEquals(Insights.Range.WEEK, Insights.parseRange(""));
        assertEquals(Insights.Range.DAY, Insights.parseRange("24h"));
        assertEquals(Insights.Range.WEEK, Insights.parseRange("7d"));
        assertEquals(Insights.Range.MONTH, Insights.parseRange("30d"));
        Exception e = assertThrows(Insights.InvalidQueryException.class, () -> Insights.parseRange("1y"));
        assertEquals("range must be 24h, 7d or 30d", e.getMessage());
    }

    @Test
    void parsesALimit() {
        assertEquals(50, Insights.parseLimit(0));
        assertEquals(1, Insights.parseLimit(1));
        assertEquals(200, Insights.parseLimit(200));
        for (long bad : new long[] {-1, 201, 3_000_000_000L}) {
            Exception e = assertThrows(Insights.InvalidQueryException.class, () -> Insights.parseLimit(bad));
            assertEquals("limit must be between 1 and 200", e.getMessage());
        }
    }

    @Test
    void countsAndBuckets() {
        Insights.Analytics got = Insights.analyze(List.of(
                item("a", Duration.ofMinutes(30), Level.CRITICAL, Outcome.DELIVERED),
                item("b", Duration.ofMinutes(90), Level.NORMAL, Outcome.HELD),
                item("c", Duration.ofMinutes(90), Level.LOW, Outcome.MERGED),
                item("d", Duration.ofHours(5), Level.HIGH, Outcome.DELIVERED),
                item("old", Duration.ofHours(48), Level.NORMAL, Outcome.HELD),
                item("e", Duration.ofHours(10), Level.NORMAL, Outcome.SUPPRESSED)), NOW, Insights.Range.DAY);

        assertEquals(new Insights.Totals(5, 1, 1, 2, 1, 2, 1, 1, 1, 0, 5), got.totals());
        assertEquals(2, got.attention().interruptions());
        assertEquals(3, got.attention().heldBack());
        assertEquals(60.0, got.attention().heldBackPercent());
        assertEquals(24, got.series().size());
        assertEquals(3600, got.bucketSeconds());
        assertEquals(NOW.minus(Duration.ofHours(24)), got.series().get(0).start());
        assertEquals(got.totals().events(),
                got.series().stream().mapToInt(b -> b.critical() + b.high() + b.normal() + b.low()).sum());
        assertEquals(1, got.series().get(23).critical());
    }

    /** Both ends of the range are inside it; the newest moment goes in the last bucket. */
    @Test
    void keepsTheEndsOfTheRange() {
        Insights.Analytics got = Insights.analyze(List.of(
                item("first", Duration.ofDays(7), Level.NORMAL, Outcome.RECORDED),
                item("last", Duration.ZERO, Level.HIGH, Outcome.DELIVERED),
                item("before", Duration.ofDays(7).plusNanos(1), Level.NORMAL, Outcome.HELD),
                item("after", Duration.ofNanos(-1), Level.NORMAL, Outcome.HELD)), NOW, Insights.Range.WEEK);
        assertEquals(2, got.totals().events());
        assertEquals(1, got.totals().recorded());
        assertEquals(1, got.series().get(0).normal());
        assertEquals(1, got.series().get(6).high());
    }

    @Test
    void anEmptyHistory() {
        Insights.Analytics got = Insights.analyze(List.of(), NOW, Insights.Range.WEEK);
        assertEquals(0, got.totals().events());
        assertEquals(0.0, got.attention().heldBackPercent());
        assertNull(got.attention().medianReadSeconds());
        assertEquals(7, got.series().size());
        assertEquals(List.of(), got.topSources());
        assertEquals(List.of(), got.topRepositories());
        assertEquals(List.of(), got.topEvents());
    }

    @Test
    void medianReadTimeAndOpenCritical() {
        Duration hour = Duration.ofHours(1);
        List<Item> items = new ArrayList<>();
        int n = 0;
        for (long after : new long[] {10, 60, 20}) {
            items.add(item("r" + n++, "acme/api", hour, Level.NORMAL, Outcome.HELD,
                    NOW.minus(hour).plusSeconds(after).plusMillis(900), null));
        }
        // Read before it arrived (clock skew): not a read time.
        items.add(item("skew", "acme/api", hour, Level.NORMAL, Outcome.HELD, NOW.minus(Duration.ofHours(2)), null));
        items.add(item("open", hour, Level.CRITICAL, Outcome.DELIVERED));
        items.add(item("ack", "acme/api", hour, Level.CRITICAL, Outcome.DELIVERED, null, NOW));
        Insights.Attention got = Insights.analyze(items, NOW, Insights.Range.DAY).attention();
        assertEquals(20L, got.medianReadSeconds());
        assertEquals(1, got.openCritical());
        assertEquals(1, got.acknowledged());
        assertEquals(3, got.readCount());
        assertEquals(2, Insights.analyze(items, NOW, Insights.Range.DAY).totals().unread());
    }

    @Test
    void topListsAreOrderedByCountThenNameBytesAndCapped() {
        List<Item> items = new ArrayList<>();
        // A supplementary character sorts after U+FFFD by bytes, as in Go, and before it by UTF-16 units.
        String supplementary = "\uD800\uDC00";
        String[] repositories = {"b", "a", "B", "\uFFFD", supplementary, "z", "z"};
        for (int i = 0; i < repositories.length; i++) {
            items.add(item("i" + i, repositories[i], Duration.ofHours(1), Level.NORMAL, Outcome.HELD, null, null));
        }
        items.add(item("none", "", Duration.ofHours(1), Level.NORMAL, Outcome.HELD, null, null));
        List<Insights.Ranked> top = Insights.analyze(items, NOW, Insights.Range.DAY).topRepositories();
        assertEquals(List.of("z", "B", "a", "b", "\uFFFD"), top.stream().map(Insights.Ranked::name).toList());
        assertEquals(2, top.get(0).count());
    }

    @Test
    void mergesAndOrdersTheTimeline() {
        List<Item> items = List.of(
                item("b", Duration.ofHours(1), Level.NORMAL, Outcome.HELD),
                item("a", Duration.ofHours(3), Level.CRITICAL, Outcome.DELIVERED));
        List<TrailRow> actions = List.of(
                new TrailRow("gone", "archived", "", NOW),
                new TrailRow("a", "acknowledge", "", NOW.minus(Duration.ofHours(2))));
        List<Insights.Entry> got = Insights.buildActivity(items, actions, 10);
        assertEquals(List.of("b:received", "a:action", "a:received"),
                got.stream().map(e -> e.eventId() + ":" + e.kind()).toList());
        assertEquals("", got.get(1).outcome());
        assertEquals(Level.CRITICAL, got.get(1).priority());
        assertEquals(2, Insights.buildActivity(items, actions, 2).size());
    }

    @Test
    void mapsTheLevel() {
        Event critical = event("a", Attention.CRITICAL, Status.SENT);
        State none = State.untouched("a");
        assertEquals(Level.CRITICAL, InboxItems.levelOf(critical, none));
        assertEquals(Level.CRITICAL, InboxItems.levelOf(critical, override(Level.LOW)));
        assertEquals(Level.HIGH, InboxItems.levelOf(event("a", Attention.STANDARD, Status.SENT), none));
        assertEquals(Level.NORMAL, InboxItems.levelOf(event("a", Attention.STANDARD, Status.QUEUED), none));
        assertEquals(Level.LOW, InboxItems.levelOf(event("a", Attention.BACKGROUND, Status.DIGEST), none));
        assertEquals(Level.HIGH,
                InboxItems.levelOf(event("a", Attention.STANDARD, Status.QUEUED), override(Level.HIGH)));
    }

    @Test
    void mapsTheOutcome() {
        assertEquals(Outcome.DELIVERED, outcome(Status.SENT));
        assertEquals(Outcome.HELD, outcome(Status.QUEUED));
        assertEquals(Outcome.HELD, outcome(Status.DELAYED));
        assertEquals(Outcome.HELD, outcome(Status.DIGEST));
        assertEquals(Outcome.SUPPRESSED, outcome(Status.BUDGET_EXCEEDED));
        assertEquals(Outcome.MERGED, outcome(Status.MERGED));
        assertEquals(Outcome.RECORDED, outcome(null));
        Event merged = event("m", Attention.BACKGROUND, null);
        merged.setMergedInto("x");
        assertEquals(Outcome.MERGED, InboxItems.outcomeOf(merged));
    }

    private static String outcome(String status) {
        return InboxItems.outcomeOf(event("a", Attention.STANDARD, status));
    }

    @Test
    void itemsHideDeletedOnesCountRepeatsAndAreNewestFirst() {
        Event original = event("a", Attention.STANDARD, Status.QUEUED);
        Event repeat = event("b", Attention.STANDARD, Status.MERGED);
        repeat.setMergedInto("a");
        Event deleted = event("c", Attention.STANDARD, Status.MERGED);
        deleted.setMergedInto("a");
        Instant later = NOW.plusSeconds(60);
        Map<String, State> states = Map.of(
                "a", new State("a", NOW, null, null, null, NOW, null, Level.LOW, later),
                "c", new State("c", null, null, NOW, null, null, null, "", NOW));
        List<Item> items = InboxItems.items(List.of(original, repeat, deleted), states);
        assertEquals(List.of("b", "a"), items.stream().map(Item::id).toList());
        Item a = items.get(1);
        assertEquals(2, a.repeatCount());
        assertEquals(Level.LOW, a.priority());
        assertEquals(later, a.updatedAt());
        assertEquals(true, a.read());
        assertNotNull(a.resolvedAt());
        assertEquals(NOW, items.get(0).updatedAt());
    }

    /** A stored override never takes a critical event out of the critical counts. */
    @Test
    void aCriticalEventIsNeverShownBelowCritical() {
        Event critical = event("a", Attention.CRITICAL, Status.SENT);
        List<Item> items = InboxItems.items(List.of(critical), Map.of("a", override(Level.LOW)));
        Insights.Analytics got = Insights.analyze(items, NOW, Insights.Range.DAY);
        assertEquals(1, got.totals().critical());
        assertEquals(0, got.totals().low());
        assertEquals(1, got.attention().openCritical());
    }
}
