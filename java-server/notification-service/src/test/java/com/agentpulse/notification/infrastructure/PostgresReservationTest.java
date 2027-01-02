package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Ports.ReservationState;
import com.agentpulse.notification.application.Ports.ReserveResult;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Rule;
import com.agentpulse.notification.domain.Status;
import com.zaxxer.hikari.HikariDataSource;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.UUID;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

/**
 * The reservation on a real PostgreSQL that the Go service migrated (see {@link PostgresEventRepositoryTest}),
 * including a database shared with Go: rows written with the SQL Go's Reserve and Complete use.
 */
class PostgresReservationTest {
    private static HikariDataSource source;
    private static PostgresEventRepository repo;
    private final String run = "java-test-res-" + UUID.randomUUID().toString().substring(0, 8) + "-";
    private final List<Notification> sent = new ArrayList<>();

    @BeforeAll
    static void connect() {
        String url = System.getenv("TEST_DATABASE_URL");
        assumeTrue(url != null && !url.isEmpty(), "TEST_DATABASE_URL not set; skipping the PostgreSQL tests");
        source = Database.connect(url);
        Database.waitForSchema(source, Duration.ofSeconds(10));
        repo = new PostgresEventRepository(source);
    }

    @AfterAll
    static void close() throws Exception {
        if (source != null) {
            try (Connection c = source.getConnection(); Statement s = c.createStatement()) {
                s.execute("DELETE FROM events WHERE id LIKE 'java-test-res-%'");
            }
            source.close();
        }
    }

    private Pipeline pipeline() {
        return pipeline(recording(), repo);
    }

    private NotificationProvider recording() {
        return new NotificationProvider() {
            @Override public void send(Notification n) {
                synchronized (sent) {
                    sent.add(n);
                }
            }
            @Override public String name() { return "recording"; }
        };
    }

    private static Pipeline pipeline(NotificationProvider provider, PostgresEventRepository store) {
        PolicyEngine engine = new PolicyEngine(List.of(new Rule("1", "advisory", "",
                new Rule.Condition("github", "security_advisory", ""),
                new Rule.Outcome("critical", "security vulnerability detected", true), false, true)));
        return new Pipeline(engine, provider, store);
    }

    /** The insert of Go's Reserve, with the database clock and a lease of {@code seconds} from now. */
    private void goReserves(String id, int seconds) throws SQLException {
        String sql = "INSERT INTO events (id, source, event_type, repository, attention_class, decision_status, "
                + "decision_reason, payload, attention_state, tenant_id, in_app, title, body, created_at, reserved_until) "
                + "VALUES (?, 'github', 'security_advisory', 'acme/api', 'critical', 'sending', 'security', '{}', 'done', "
                + "'default', FALSE, '', '', COALESCE(NULL, NOW()), NOW() + ? * INTERVAL '1 microsecond') "
                + "ON CONFLICT (id) DO NOTHING";
        try (Connection c = source.getConnection(); PreparedStatement ps = c.prepareStatement(sql)) {
            ps.setString(1, id);
            ps.setLong(2, seconds * 1_000_000L);
            ps.executeUpdate();
        }
    }

    private String column(String id, String column) throws SQLException {
        try (Connection c = source.getConnection();
             PreparedStatement ps = c.prepareStatement("SELECT " + column + "::text FROM events WHERE id = ?")) {
            ps.setString(1, id);
            try (ResultSet rs = ps.executeQuery()) {
                assertTrue(rs.next(), "no row " + id);
                return rs.getString(1);
            }
        }
    }

    private Event critical(String id) {
        return new Event(id, "github", "security_advisory", "acme/api", null);
    }

    @Test
    void thePostgresRepositoryKeepsTheReservationContract() {
        ReservationContract.run(repo, run);
    }

    @Test
    void aRaceForOneReservationHasOneWinner() throws Exception {
        int callers = 10; // the pool's size, so each caller has its own connection
        CyclicBarrier start = new CyclicBarrier(callers);
        ExecutorService pool = Executors.newFixedThreadPool(callers);
        try {
            List<Future<ReserveResult>> calls = new ArrayList<>();
            for (int i = 0; i < callers; i++) {
                calls.add(pool.submit(() -> {
                    start.await(10, TimeUnit.SECONDS);
                    return repo.reserve(ReservationContract.reserved(run + "race"), ReservationContract.LIVE);
                }));
            }
            int winners = 0;
            for (Future<ReserveResult> call : calls) {
                ReserveResult result = call.get(30, TimeUnit.SECONDS);
                if (result == ReserveResult.RESERVED) {
                    winners++;
                } else {
                    assertEquals(ReserveResult.HELD, result);
                }
            }
            assertEquals(1, winners);
        } finally {
            pool.shutdownNow();
        }
    }

    @Test
    void theLeaseUsesTheDatabaseClockAndCompleteClearsIt() throws Exception {
        String id = run + "lease";
        repo.reserve(ReservationContract.reserved(id), Duration.ofMinutes(2));
        assertEquals("true", column(id, "(reserved_until BETWEEN NOW() + INTERVAL '90 seconds' AND NOW() + INTERVAL '2 minutes')"));

        Event done = ReservationContract.reserved(id);
        done.getDecisionState().setStatus(Status.SENT);
        repo.complete(done);
        assertEquals("sent", column(id, "decision_status"));
        assertEquals("true", column(id, "(reserved_until IS NULL)"));
    }

    @Test
    void aReservationGoHoldsIsAnsweredInProgressAndNothingIsSent() throws Exception {
        String id = run + "go-live";
        goReserves(id, 120);

        assertThrows(Pipeline.DeliveryInProgressException.class, () -> pipeline().handle(critical(id)));

        assertTrue(sent.isEmpty());
        assertEquals(ReserveResult.HELD, repo.reserve(ReservationContract.reserved(id), ReservationContract.LIVE));
        assertEquals("sending", column(id, "decision_status"));
    }

    @Test
    void aReservationGoLeftBehindIsTakenOverAndSentOnce() throws Exception {
        String id = run + "go-stale";
        goReserves(id, -1);

        Event out = pipeline().handle(critical(id));

        assertEquals(Status.SENT, out.getDecisionState().getStatus());
        assertEquals(1, sent.size());
        assertEquals("sent", column(id, "decision_status"));
        assertEquals("default", column(id, "tenant_id"));
        assertEquals("true", column(id, "(reserved_until IS NULL)"));
        assertThrows(Pipeline.DuplicateDeliveryException.class, () -> pipeline().handle(critical(id)));
        assertEquals(1, sent.size());
    }

    @Test
    void anEventGoCompletedIsADuplicate() throws Exception {
        String id = run + "go-sent";
        goReserves(id, 120);
        try (Connection c = source.getConnection(); Statement s = c.createStatement()) {
            s.execute("UPDATE events SET decision_status = 'sent', reserved_until = NULL WHERE id = '" + id
                    + "' AND tenant_id = 'default' AND decision_status = 'sending'");
        }

        assertThrows(Pipeline.DuplicateDeliveryException.class, () -> pipeline().handle(critical(id)));

        assertTrue(sent.isEmpty());
    }

    /** Ids are unique across tenants, so Java sees a tenant's reservation but never completes or releases it. */
    @Test
    void completeAndReleaseLeaveAnotherTenantsReservationAlone() throws Exception {
        String id = run + "tenant";
        goReserves(id, 120);
        try (Connection c = source.getConnection(); Statement s = c.createStatement()) {
            s.execute("UPDATE events SET tenant_id = 'acme' WHERE id = '" + id + "'");
        }
        Event done = ReservationContract.reserved(id);
        done.getDecisionState().setStatus(Status.SENT);

        repo.complete(done);
        repo.release(done);

        assertEquals(ReservationState.IN_FLIGHT, repo.lookup(id));
        assertEquals("sending", column(id, "decision_status"));
    }

    /** Two replicas: each has its own pool, and only the database stands between them. */
    @Test
    void concurrentPipelinesOnOneDatabaseSendOnce() throws Exception {
        String id = run + "replicas";
        int callers = 8;
        CountDownLatch refused = new CountDownLatch(callers - 1);
        CountDownLatch gate = new CountDownLatch(1);
        AtomicInteger sends = new AtomicInteger();
        NotificationProvider held = new NotificationProvider() {
            @Override public void send(Notification n) {
                sends.incrementAndGet();
                try {
                    gate.await(20, TimeUnit.SECONDS);
                } catch (InterruptedException e) {
                    throw new PortException("interrupted", e);
                }
            }
            @Override public String name() { return "held"; }
        };
        ExecutorService pool = Executors.newFixedThreadPool(callers);
        try (HikariDataSource other = Database.connect(System.getenv("TEST_DATABASE_URL"))) {
            List<Pipeline> replicas = List.of(pipeline(held, repo), pipeline(held, new PostgresEventRepository(other)));
            CyclicBarrier start = new CyclicBarrier(callers);
            List<Future<Boolean>> calls = new ArrayList<>();
            for (int i = 0; i < callers; i++) {
                Pipeline replica = replicas.get(i % 2);
                calls.add(pool.submit(() -> {
                    start.await(10, TimeUnit.SECONDS);
                    try {
                        replica.handle(critical(id));
                        return true;
                    } catch (Pipeline.DeliveryInProgressException | Pipeline.DuplicateDeliveryException e) {
                        refused.countDown();
                        return false;
                    }
                }));
            }
            assertTrue(refused.await(20, TimeUnit.SECONDS), "the others are refused while the send runs");
            gate.countDown();
            int delivered = 0;
            for (Future<Boolean> call : calls) {
                delivered += call.get(20, TimeUnit.SECONDS) ? 1 : 0;
            }
            assertEquals(1, delivered);
        } finally {
            gate.countDown();
            pool.shutdownNow();
        }
        assertEquals(1, sends.get());
        assertEquals("sent", column(id, "decision_status"));
    }

    /** A real read-only session, as after a failover: the lookup reads, every write is refused. */
    @Test
    void aReadOnlyDatabaseStillSendsTheAlert() {
        String url = System.getenv("TEST_DATABASE_URL");
        String readOnly = url + (url.contains("?") ? "&" : "?") + "options=-c%20default_transaction_read_only%3Don";
        String id = run + "read-only";
        try (HikariDataSource replica = Database.connect(readOnly)) {
            PostgresEventRepository store = new PostgresEventRepository(replica);
            assertEquals(ReservationState.ABSENT, store.lookup(id));
            assertThrows(PortException.class, () -> store.reserve(ReservationContract.reserved(id), ReservationContract.LIVE));

            // The outcome cannot be stored either, so the sender is told to retry after the alert went out.
            assertThrows(Pipeline.PipelineException.class, () -> pipeline(recording(), store).handle(critical(id)));

            assertEquals(1, sent.size());
        }
        assertEquals(ReservationState.ABSENT, repo.lookup(id));
    }

    /** A temporary table hides the real one on this one connection, so the shared schema is not touched. */
    @Test
    void theStartRefusesASchemaWithoutReservedUntil() throws Exception {
        try (HikariDataSource one = Database.connect(System.getenv("TEST_DATABASE_URL"))) {
            one.setMaximumPoolSize(1);
            try (Connection c = one.getConnection(); Statement s = c.createStatement()) {
                s.execute("CREATE TEMP TABLE events (LIKE public.events)");
                s.execute("ALTER TABLE pg_temp.events DROP COLUMN reserved_until");
            }
            PortException e = assertThrows(PortException.class, () -> Database.waitForSchema(one, Duration.ZERO));
            assertTrue(e.getMessage().contains("reserved_until"), e.getMessage());
        }
    }

    /**
     * The search path of this one connection has only temporary events and users tables. Thus it has no schedule_leases.
     * The users table is necessary because the start checks users.email_verified before schedule_leases.
     * The auth_tokens table is necessary because the start checks it before schedule_leases (milestone 47b).
     */
    @Test
    void theStartRefusesASchemaWithoutScheduleLeases() throws Exception {
        try (HikariDataSource one = Database.connect(System.getenv("TEST_DATABASE_URL"))) {
            one.setMaximumPoolSize(1);
            try (Connection c = one.getConnection(); Statement s = c.createStatement()) {
                s.execute("CREATE TEMP TABLE events (LIKE public.events)");
                s.execute("CREATE TEMP TABLE users (LIKE public.users)");
                s.execute("CREATE TEMP TABLE auth_tokens (LIKE public.auth_tokens)");
                s.execute("SET search_path TO pg_temp");
            }
            PortException e = assertThrows(PortException.class, () -> Database.waitForSchema(one, Duration.ZERO));
            assertTrue(e.getMessage().contains("schedule_leases"), e.getMessage());
        }
    }

    /** The search path has temporary events and users tables only, so the start stops at the missing auth_tokens. */
    @Test
    void theStartRefusesASchemaWithoutAuthTokens() throws Exception {
        try (HikariDataSource one = Database.connect(System.getenv("TEST_DATABASE_URL"))) {
            one.setMaximumPoolSize(1);
            try (Connection c = one.getConnection(); Statement s = c.createStatement()) {
                s.execute("CREATE TEMP TABLE events (LIKE public.events)");
                s.execute("CREATE TEMP TABLE users (LIKE public.users)");
                s.execute("SET search_path TO pg_temp");
            }
            PortException e = assertThrows(PortException.class, () -> Database.waitForSchema(one, Duration.ZERO));
            assertTrue(e.getMessage().contains("auth_tokens"), e.getMessage());
        }
    }
}
