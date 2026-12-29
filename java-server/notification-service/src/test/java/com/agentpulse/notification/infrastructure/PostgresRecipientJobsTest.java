package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Delivery;
import com.zaxxer.hikari.HikariDataSource;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

/**
 * Only the Go service creates a job for one person of the console workspace. On a shared database, this service must
 * not claim it. This service cannot find the person, so it would use the workspace targets. The list shows the job.
 * Set TEST_DATABASE_URL (see {@link PostgresEventRepositoryTest}). Without it, JUnit skips the test.
 */
class PostgresRecipientJobsTest {
    private static final String RUN = "rcpt-" + UUID.randomUUID().toString().substring(0, 8) + "-";

    private static HikariDataSource source;

    @BeforeAll
    static void connect() {
        String url = System.getenv("TEST_DATABASE_URL");
        assumeTrue(url != null && !url.isEmpty(), "TEST_DATABASE_URL not set; skipping the PostgreSQL tests");
        source = Database.connect(url);
        Database.waitForSchema(source, Duration.ofSeconds(10));
    }

    @AfterAll
    static void clean() throws SQLException {
        if (source != null) {
            execute("DELETE FROM delivery_jobs WHERE id LIKE '" + RUN + "%'");
            source.close();
        }
    }

    @Test
    void aJobWithARecipientIsLeftForTheGoService() throws SQLException {
        String personal = RUN + "personal";
        String workspace = RUN + "workspace";
        // This is the oldest job. A claim without the filter takes it first.
        execute("INSERT INTO delivery_jobs (id, event_id, channel, title, status, next_attempt_at, recipient_id) VALUES ('"
                + personal + "','" + personal + "','email','t','pending',NOW() - interval '60 days','user-1')");
        execute("INSERT INTO delivery_jobs (id, event_id, channel, title, status, next_attempt_at) VALUES ('"
                + workspace + "','" + workspace + "','email','t','pending',NOW() - interval '59 days')");

        PostgresDeliveryStore store = new PostgresDeliveryStore(source);
        List<String> claimed = store.claim(Instant.now(), Duration.ofMinutes(1), 2).stream().map(Delivery.Job::id).toList();

        assertFalse(claimed.contains(personal), "claimed a job for one person: " + claimed);
        assertTrue(claimed.contains(workspace), "the workspace job was not claimed: " + claimed);
        assertTrue(store.list(10_000).stream().anyMatch(j -> j.id().equals(personal)), "the list hides the job");
    }

    private static void execute(String sql) throws SQLException {
        try (Connection c = source.getConnection(); PreparedStatement ps = c.prepareStatement(sql)) {
            ps.execute();
        }
    }
}
