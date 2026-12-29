package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Rule;
import com.agentpulse.notification.domain.Status;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;

import javax.sql.DataSource;
import java.lang.reflect.Proxy;
import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.time.Duration;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Needs no database. A stub driver and a stub pool give no answer, as a connection that stops. */
class PostgresReserveDeadlineTest {
    private final CountDownLatch released = new CountDownLatch(1);

    private static <T> T stub(Class<T> type, java.lang.reflect.InvocationHandler handler) {
        return type.cast(Proxy.newProxyInstance(type.getClassLoader(), new Class<?>[] {type}, handler));
    }

    /** Reads find nothing and writes succeed, but the INSERT ... RETURNING of the reservation hangs. */
    private DataSource hangingOnReserve() {
        ResultSet empty = stub(ResultSet.class, (p, m, a) -> m.getName().equals("next") ? Boolean.FALSE : null);
        Connection connection = stub(Connection.class, (p, m, a) -> {
            if (!m.getName().equals("prepareStatement")) {
                return null;
            }
            boolean reserving = ((String) a[0]).endsWith("RETURNING id");
            return stub(PreparedStatement.class, (q, method, args) -> switch (method.getName()) {
                case "executeQuery" -> {
                    if (reserving) {
                        released.await();
                    }
                    yield empty;
                }
                case "executeUpdate" -> 0;
                default -> null;
            });
        });
        return stub(DataSource.class, (p, m, a) -> m.getName().equals("getConnection") ? connection : null);
    }

    /** Gives {@code answered} connections. Later requests wait for the release, and then they fail. */
    private DataSource poolThatStopsAnswering(int answered) {
        DataSource working = hangingOnReserve();
        AtomicInteger requests = new AtomicInteger();
        return stub(DataSource.class, (p, m, a) -> {
            if (!m.getName().equals("getConnection")) {
                return null;
            }
            if (requests.getAndIncrement() < answered) {
                return working.getConnection();
            }
            released.await();
            throw new SQLException("pool closed");
        });
    }

    private static Pipeline criticalPipeline(NotificationProvider provider, DataSource pool) {
        PolicyEngine engine = new PolicyEngine(List.of(new Rule("1", "advisory", "",
                new Rule.Condition("github", "security_advisory", ""),
                new Rule.Outcome("critical", "security vulnerability detected", true), false, true)));
        return new Pipeline(engine, provider, new PostgresEventRepository(pool));
    }

    private static Event advisory(String id) {
        return new Event(id, "github", "security_advisory", "acme/api", null);
    }

    private static NotificationProvider counting(AtomicInteger sends, CountDownLatch sent) {
        return new NotificationProvider() {
            @Override public void send(Notification n) {
                sends.incrementAndGet();
                sent.countDown();
            }
            @Override public String name() { return "recording"; }
        };
    }

    /** The pool answers only the duplicate read. The service stops the reservation and sends the alert. */
    @Test
    @Timeout(30)
    void aPoolThatNeverAnswersStillSendsTheAlert() throws Exception {
        AtomicInteger sends = new AtomicInteger();
        CountDownLatch sent = new CountDownLatch(1);
        Pipeline pipeline = criticalPipeline(counting(sends, sent), poolThatStopsAnswering(1));
        ExecutorService request = Executors.newSingleThreadExecutor();
        try {
            long start = System.nanoTime();
            Future<Event> answer = request.submit(() -> pipeline.handle(advisory("silent")));

            assertTrue(sent.await(8, TimeUnit.SECONDS), "sent while the pool is still silent");
            Duration took = Duration.ofNanos(System.nanoTime() - start);
            assertTrue(took.compareTo(Duration.ofSeconds(5)) >= 0, "after the reservation limit, took " + took);
            assertEquals(1, sends.get());

            released.countDown(); // the final write fails, so the sender must retry
            ExecutionException failed = assertThrows(ExecutionException.class, () -> answer.get(10, TimeUnit.SECONDS));
            assertTrue(failed.getCause() instanceof Pipeline.PipelineException);
        } finally {
            released.countDown();
            request.shutdownNow();
        }
    }

    /** Owner decision A1: with a silent pool, a critical alert is sent after the read and reservation limits. */
    @Test
    @Timeout(30)
    void aPoolThatAnswersNothingStillSendsTheAlert() throws Exception {
        AtomicInteger sends = new AtomicInteger();
        CountDownLatch sent = new CountDownLatch(1);
        Pipeline pipeline = criticalPipeline(counting(sends, sent), poolThatStopsAnswering(0));
        ExecutorService request = Executors.newSingleThreadExecutor();
        try {
            long start = System.nanoTime();
            Future<Event> answer = request.submit(() -> pipeline.handle(advisory("unread")));

            assertTrue(sent.await(13, TimeUnit.SECONDS), "sent while the pool is still silent");
            Duration took = Duration.ofNanos(System.nanoTime() - start);
            assertTrue(took.compareTo(Duration.ofSeconds(10)) >= 0, "after both limits, took " + took);
            assertEquals(1, sends.get());

            released.countDown();
            ExecutionException failed = assertThrows(ExecutionException.class, () -> answer.get(10, TimeUnit.SECONDS));
            assertTrue(failed.getCause() instanceof Pipeline.PipelineException);
        } finally {
            released.countDown();
            request.shutdownNow();
        }
    }

    /** For a standard event, a read with no answer releases the request thread and returns an error. */
    @Test
    @Timeout(30)
    void aLookupThatHangsAnswersAStandardEventWithAnError() {
        AtomicInteger sends = new AtomicInteger();
        Pipeline pipeline = criticalPipeline(counting(sends, new CountDownLatch(1)), poolThatStopsAnswering(0));
        long start = System.nanoTime();
        try {
            assertThrows(PortException.class,
                    () -> pipeline.handle(new Event("unread", "github", "star", "acme/api", null)));

            Duration took = Duration.ofNanos(System.nanoTime() - start);
            assertTrue(took.compareTo(Duration.ofSeconds(5)) >= 0 && took.compareTo(Duration.ofSeconds(8)) < 0,
                    "bounded near 5 seconds, took " + took);
            assertEquals(0, sends.get());
        } finally {
            released.countDown();
        }
    }

    /** The limits that the repository sets on the connections and statements of one call. */
    private static final class Limits {
        final List<Integer> network = new CopyOnWriteArrayList<>();
        final List<Integer> statement = new CopyOnWriteArrayList<>();
    }

    /** Records the limits. Each query waits for {@code queries}; each update succeeds. */
    private static DataSource recording(Limits limits, CountDownLatch queries) {
        PreparedStatement statement = stub(PreparedStatement.class, (p, m, a) -> switch (m.getName()) {
            case "setQueryTimeout" -> {
                limits.statement.add((Integer) a[0]);
                yield null;
            }
            case "executeQuery" -> {
                queries.await();
                throw new SQLException("connection closed");
            }
            case "executeUpdate" -> 1;
            default -> null;
        });
        Connection connection = stub(Connection.class, (p, m, a) -> {
            if (m.getName().equals("setNetworkTimeout")) {
                limits.network.add((Integer) a[1]);
            }
            return m.getName().equals("prepareStatement") ? statement : null;
        });
        return stub(DataSource.class, (p, m, a) -> m.getName().equals("getConnection") ? connection : null);
    }

    /** The pool gives a connection, and then the statement gets no answer. */
    @Test
    @Timeout(30)
    void aLookupWhoseStatementNeverAnswersIsBounded() {
        Limits limits = new Limits();
        PostgresEventRepository repository = new PostgresEventRepository(recording(limits, released));
        long start = System.nanoTime();
        try {
            assertThrows(PortException.class, () -> repository.lookup("unread"));

            Duration took = Duration.ofNanos(System.nanoTime() - start);
            assertTrue(took.compareTo(Duration.ofSeconds(5)) >= 0 && took.compareTo(Duration.ofSeconds(8)) < 0,
                    "bounded near 5 seconds, took " + took);
            assertEquals(List.of(10_000), limits.network);
            assertEquals(List.of(5), limits.statement);
        } finally {
            released.countDown();
        }
    }

    @Test
    void saveHasAStatementAndNetworkLimit() {
        Limits limits = new Limits();

        new PostgresEventRepository(recording(limits, released)).save(advisory("saved"));

        assertEquals(List.of(10_000), limits.network);
        assertEquals(List.of(5), limits.statement);
    }

    @Test
    void completeAndReleaseHaveAStatementAndNetworkLimit() {
        Limits limits = new Limits();
        PostgresEventRepository repository = new PostgresEventRepository(recording(limits, released));

        repository.complete(advisory("done"));
        repository.release(advisory("done"));

        assertEquals(List.of(10_000, 10_000), limits.network);
        assertEquals(List.of(2, 2), limits.statement);
    }

    @Test
    @Timeout(30)
    void aReserveThatHangsStillSendsTheAlert() {
        AtomicInteger sends = new AtomicInteger();
        NotificationProvider provider = new NotificationProvider() {
            @Override public void send(Notification n) { sends.incrementAndGet(); }
            @Override public String name() { return "recording"; }
        };
        PolicyEngine engine = new PolicyEngine(List.of(new Rule("1", "advisory", "",
                new Rule.Condition("github", "security_advisory", ""),
                new Rule.Outcome("critical", "security vulnerability detected", true), false, true)));
        Pipeline pipeline = new Pipeline(engine, provider, new PostgresEventRepository(hangingOnReserve()));
        long start = System.nanoTime();
        try {
            Event out = pipeline.handle(new Event("hung", "github", "security_advisory", "acme/api", null));

            Duration took = Duration.ofNanos(System.nanoTime() - start);
            assertEquals(Status.SENT, out.getDecisionState().getStatus());
            assertEquals(1, sends.get());
            assertTrue(took.compareTo(Duration.ofSeconds(5)) >= 0, "waited for the reservation, took " + took);
            assertTrue(took.compareTo(Duration.ofSeconds(8)) < 0, "bounded near 5 seconds, took " + took);
        } finally {
            released.countDown();
        }
    }
}
