package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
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
import java.time.Duration;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Needs no database: a stand-in driver whose reserving write never answers, as on a hung connection. */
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
            assertTrue(took.compareTo(Duration.ofSeconds(8)) < 0, "bounded near 5 seconds, took " + took);
        } finally {
            released.countDown();
        }
    }
}
