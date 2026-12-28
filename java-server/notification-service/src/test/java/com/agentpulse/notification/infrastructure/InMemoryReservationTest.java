package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Ports.ReservationState;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneId;
import java.time.ZoneOffset;

import static org.junit.jupiter.api.Assertions.assertEquals;

class InMemoryReservationTest {
    @Test
    void theMemoryRepositoryKeepsTheReservationContract() {
        ReservationContract.run(new InMemoryEventRepository(Clock.systemUTC()), "r-");
    }

    @Test
    void theLeaseIsMeasuredWithTheInjectedClock() {
        Instant[] now = {Instant.parse("2026-01-02T03:00:00Z")};
        Clock clock = new Clock() {
            @Override public ZoneId getZone() { return ZoneOffset.UTC; }
            @Override public Clock withZone(ZoneId zone) { return this; }
            @Override public Instant instant() { return now[0]; }
        };
        InMemoryEventRepository repo = new InMemoryEventRepository(clock);
        repo.reserve(ReservationContract.reserved("c"), Duration.ofMinutes(2));

        now[0] = now[0].plus(Duration.ofMinutes(2));
        assertEquals(ReservationState.IN_FLIGHT, repo.lookup("c"));
        now[0] = now[0].plusSeconds(1);
        assertEquals(ReservationState.STALE, repo.lookup("c"));
    }
}
