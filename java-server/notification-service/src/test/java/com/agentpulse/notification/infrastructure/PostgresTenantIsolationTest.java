package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Delivery;
import com.agentpulse.notification.application.Digests;
import com.agentpulse.notification.application.Feedback;
import com.agentpulse.notification.application.InboxItems;
import com.agentpulse.notification.application.Learning;
import com.agentpulse.notification.application.Overrides;
import com.agentpulse.notification.application.Tuning;
import com.agentpulse.notification.domain.Event;
import com.zaxxer.hikari.HikariDataSource;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.UUID;
import java.util.function.Function;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

/**
 * Rows of an app integration's tenant, which only the Go service writes, are never shown, claimed or changed by this
 * service on a shared database. The rows are inserted with plain SQL beside one row of the console workspace per table,
 * inserted without naming {@code tenant_id} as this service's own inserts are. Set TEST_DATABASE_URL (see
 * {@link PostgresEventRepositoryTest}); without it the tests are skipped.
 */
class PostgresTenantIsolationTest {
    /** Far above any version this service's tests create. */
    private static final int TENANT_VERSION = 1_000_000;

    private static HikariDataSource source;
    private static final String RUN = "iso-" + UUID.randomUUID().toString().substring(0, 8) + "-";
    private static final String MINE = RUN + "mine";
    private static final String THEIRS = RUN + "theirs";

    @BeforeAll
    static void seed() throws SQLException {
        String url = System.getenv("TEST_DATABASE_URL");
        assumeTrue(url != null && !url.isEmpty(), "TEST_DATABASE_URL not set; skipping the PostgreSQL tests");
        source = Database.connect(url);
        Database.waitForSchema(source, Duration.ofSeconds(10));

        execute("INSERT INTO events (id, source, event_type) VALUES ('" + MINE + "','github','push')");
        execute("INSERT INTO events (id, source, event_type, tenant_id) VALUES ('" + THEIRS + "','taskify','task.created','acme')");

        execute("INSERT INTO delivery_jobs (id, event_id, channel, title, status, next_attempt_at) VALUES ('" + MINE + "','" + MINE
                + "','slack','t','pending',NOW() - interval '1 minute')");
        // Older than any other job, so a claim without the filter would take these first.
        execute("INSERT INTO delivery_jobs (id, event_id, channel, title, status, next_attempt_at, tenant_id) VALUES ('" + THEIRS
                + "','" + THEIRS + "','email','t','pending',NOW() - interval '30 days','acme')");
        execute("INSERT INTO delivery_jobs (id, event_id, channel, title, status, next_attempt_at, tenant_id) VALUES ('" + THEIRS
                + "-dead','" + THEIRS + "','slack','t','dead',NOW(),'acme')");

        // What the Go inbox writes. The rows go with their events.
        execute("INSERT INTO notification_state (event_id, read_at, archived_at, acknowledged_at, resolved_at, snoozed_until, "
                + "priority_override, updated_at) VALUES ('" + MINE + "','2026-01-01T00:00:01Z','2026-01-01T00:00:02Z',"
                + "'2026-01-01T00:00:03Z','2026-01-01T00:00:04Z','2026-01-01T00:00:05Z','low','2026-01-01T00:00:06.123456Z')");
        execute("INSERT INTO notification_state (event_id, deleted_at) VALUES ('" + THEIRS + "',NOW())");
        // Far in the future, so these are the newest rows of the trail.
        execute("INSERT INTO event_trail (event_id, step, detail, at) VALUES ('" + MINE + "','snooze','until later','2999-01-01T00:00:00Z')");
        execute("INSERT INTO event_trail (event_id, step, at) VALUES ('" + MINE + "','archive','2999-01-01T00:00:00Z')");
        execute("INSERT INTO event_trail (event_id, step, at) VALUES ('" + THEIRS + "','delete','2999-01-02T00:00:00Z')");

        for (String[] row : new String[][] {{MINE, "default"}, {THEIRS, "acme"}}) {
            String id = row[0];
            String tenant = row[1];
            String column = tenant.equals("default") ? "" : ", tenant_id";
            String value = tenant.equals("default") ? "" : ",'" + tenant + "'";
            String now = Instant.now().toString();
            execute("INSERT INTO digests (id, window_end, body" + column + ") VALUES ('" + id + "',NOW(),'{\"id\":\"" + id
                    + "\",\"from\":\"" + now + "\",\"to\":\"" + now + "\",\"createdAt\":\"" + now + "\"}'" + value + ")");
            execute("INSERT INTO feedback (id, event_id, action" + column + ") VALUES ('" + id + "','" + RUN + "event','dismissed'"
                    + value + ")");
            execute("INSERT INTO overrides (id, scope_key, source, mode" + column + ") VALUES ('" + id + "','" + id
                    + "','github','never'" + value + ")");
            execute("INSERT INTO learning_suggestions (id, status, body" + column + ") VALUES ('" + id + "','pending','{\"id\":\"" + id
                    + "\",\"status\":\"pending\",\"createdAt\":\"" + now + "\",\"updatedAt\":\"" + now + "\"}'" + value + ")");
            execute("INSERT INTO learning_adjustments (id, scope_key, source, event_type, delta, status, version" + column + ") VALUES ('"
                    + id + "','" + id + "','github','push',-5,'retired'," + (tenant.equals("default") ? 1 : TENANT_VERSION) + value + ")");
        }
    }

    @AfterAll
    static void clean() throws SQLException {
        if (source == null) {
            return;
        }
        for (String table : List.of("delivery_jobs", "events", "digests", "feedback", "overrides", "learning_suggestions",
                "learning_adjustments")) {
            execute("DELETE FROM " + table + " WHERE id LIKE '" + RUN + "%'");
        }
        source.close();
    }

    private static void execute(String sql) throws SQLException {
        try (Connection c = source.getConnection(); Statement s = c.createStatement()) {
            s.execute(sql);
        }
    }

    private static int count(String sql) throws SQLException {
        try (Connection c = source.getConnection(); Statement s = c.createStatement(); ResultSet rs = s.executeQuery(sql)) {
            rs.next();
            return rs.getInt(1);
        }
    }

    private static <T> void onlyMine(List<T> list, Function<T, String> id) {
        List<String> ids = list.stream().map(id).filter(i -> i.startsWith(RUN)).toList();
        assertEquals(List.of(MINE), ids);
    }

    @Test
    void eventsAreNotListed() {
        PostgresEventRepository repo = new PostgresEventRepository(source);
        onlyMine(repo.listRecent(1000), Event::getId);
        assertTrue(repo.exists(THEIRS), "ids are unique across tenants, so the duplicate check sees them all");
    }

    @Test
    void inboxStateAndTrailAreNotRead() {
        InboxStateStores.Postgres reader = new InboxStateStores.Postgres(source);
        java.util.Map<String, InboxItems.State> states = reader.all();
        assertFalse(states.containsKey(THEIRS));
        assertEquals(new InboxItems.State(MINE, Instant.parse("2026-01-01T00:00:01Z"), Instant.parse("2026-01-01T00:00:02Z"),
                null, Instant.parse("2026-01-01T00:00:03Z"), Instant.parse("2026-01-01T00:00:04Z"),
                Instant.parse("2026-01-01T00:00:05Z"), "low", Instant.parse("2026-01-01T00:00:06.123456Z")), states.get(MINE));

        // Equal times: the later row first. The tenant's newer row is not there.
        Instant at = Instant.parse("2999-01-01T00:00:00Z");
        assertEquals(List.of(new InboxItems.TrailRow(MINE, "archive", "", at),
                new InboxItems.TrailRow(MINE, "snooze", "until later", at)), reader.recentTrail(2));
    }

    @Test
    void deliveriesAreNeitherListedClaimedNorRetried() throws SQLException {
        PostgresDeliveryStore store = new PostgresDeliveryStore(source);
        onlyMine(store.list(1000), Delivery.Job::id);
        int tenantDead = count("SELECT COUNT(*) FROM delivery_jobs WHERE status = 'dead' AND tenant_id <> 'default'");
        int allDead = count("SELECT COUNT(*) FROM delivery_jobs WHERE status = 'dead'");
        assertEquals(allDead - tenantDead, store.counts().getOrDefault("dead", 0));
        assertThrows(Delivery.NotFoundException.class, () -> store.requeue(THEIRS + "-dead", Instant.now()));
        assertThrows(Delivery.NotFoundException.class, () -> store.requeue(THEIRS, Instant.now()));
        assertFalse(store.claim(Instant.now(), Duration.ofMinutes(1), 1000).stream().anyMatch(j -> j.id().startsWith(THEIRS)));
        assertEquals(2, count("SELECT COUNT(*) FROM delivery_jobs WHERE id LIKE '" + THEIRS + "%' AND attempts = 0"));
    }

    @Test
    void digestsAreNotShown() {
        DigestStores.Postgres store = new DigestStores.Postgres(source);
        onlyMine(store.list(1000), Digests.Digest::id);
        assertThrows(Digests.NotFoundException.class, () -> store.get(THEIRS));
    }

    @Test
    void feedbackIsNotRead() {
        FeedbackStores.PostgresFeedback store = new FeedbackStores.PostgresFeedback(source);
        onlyMine(store.list(new Feedback.Filter(RUN + "event", "", Instant.EPOCH, 0)), Feedback.Entry::id);
    }

    @Test
    void overridesAreNeitherLoadedNorDeleted() throws SQLException {
        FeedbackStores.PostgresOverrides store = new FeedbackStores.PostgresOverrides(source);
        onlyMine(store.load(), Overrides.Override::id);
        assertThrows(Overrides.NotFoundException.class, () -> store.delete(THEIRS));
        assertEquals(1, count("SELECT COUNT(*) FROM overrides WHERE id = '" + THEIRS + "'"));
    }

    /** The one deliberate exception here: the queue gauge describes the whole deployment, with no tenant label. */
    @Test
    void theQueueDepthCountsEveryTenantAndNeverSentJobs() throws SQLException {
        execute("INSERT INTO delivery_jobs (id, event_id, channel, title, status, next_attempt_at) VALUES ('" + MINE
                + "-sent','" + MINE + "','teams','t','sent',NOW())");
        java.util.Map<String, Integer> depth = new PostgresDeliveryStore(source).depth();
        assertFalse(depth.containsKey(Delivery.Status.SENT));
        for (String status : new String[] {"pending", "sending", "dead"}) {
            assertEquals(count("SELECT COUNT(*) FROM delivery_jobs WHERE status = '" + status + "'"),
                    depth.getOrDefault(status, 0).intValue(), status);
        }
        assertTrue(depth.get("dead") > count("SELECT COUNT(*) FROM delivery_jobs WHERE status = 'dead' AND tenant_id = 'default'"));
    }

    @Test
    void suggestionsAreNotShown() {
        LearningStores.Postgres store = new LearningStores.Postgres(source);
        onlyMine(store.list(""), Learning.Suggestion::id);
        onlyMine(store.list("pending"), Learning.Suggestion::id);
        assertThrows(Learning.NotFoundException.class, () -> store.get(THEIRS));
    }

    @Test
    void adjustmentsAreNotShownAndDoNotMoveTheVersion() {
        TuningStores.PostgresAdjustments store = new TuningStores.PostgresAdjustments(source);
        onlyMine(store.list("retired"), Tuning.Adjustment::id);
        assertThrows(Tuning.NotFoundException.class, () -> store.get(THEIRS));
        assertTrue(store.maxVersion() < TENANT_VERSION);
    }
}
