package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.LeasesTest;
import com.zaxxer.hikari.HikariDataSource;
import org.junit.jupiter.api.Test;

import java.sql.Connection;
import java.sql.Statement;
import java.time.Duration;
import java.util.UUID;

import static org.junit.jupiter.api.Assumptions.assumeTrue;

/**
 * Runs the lease contract on a real PostgreSQL database that the Go service migrated. Set TEST_DATABASE_URL.
 * Without it, the test does not run. The test uses its own lease names and then removes them.
 */
class PostgresScheduleLeasesTest {
    @Test
    void thePostgresStoreKeepsTheContract() throws Exception {
        String url = System.getenv("TEST_DATABASE_URL");
        assumeTrue(url != null && !url.isEmpty(), "TEST_DATABASE_URL not set; skipping the PostgreSQL tests");
        String prefix = "java-test-" + UUID.randomUUID() + "-";
        try (HikariDataSource source = Database.connect(url)) {
            Database.waitForSchema(source, Duration.ofSeconds(10));
            try {
                LeasesTest.contract(new ScheduleLeases(source), prefix);
            } finally {
                try (Connection c = source.getConnection(); Statement s = c.createStatement()) {
                    s.execute("DELETE FROM schedule_leases WHERE name LIKE 'java-test-%'");
                }
            }
        }
    }
}
