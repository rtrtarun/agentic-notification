package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Fakes.CountingBudget;
import com.agentpulse.notification.application.Fakes.CountingClassifier;
import com.agentpulse.notification.application.Fakes.CountingOutbox;
import com.agentpulse.notification.application.Fakes.CountingPreferences;
import com.agentpulse.notification.application.Ports.Adjustment;
import com.agentpulse.notification.application.Ports.EventRepository;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Ports.ReservationState;
import com.agentpulse.notification.application.Ports.ReserveResult;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Status;
import com.agentpulse.notification.infrastructure.FeedbackStores;
import com.agentpulse.notification.infrastructure.InMemoryEventRepository;
import com.agentpulse.notification.infrastructure.MemoryStores;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.time.ZoneOffset;
import java.time.ZoneId;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Reserve, then deliver: one critical event is sent once, however many requests carry it (Go's cases). */
class CriticalReservationTest {
    private static final int CALLERS = 10;

    /** Counts sends; can hold a send open and can fail it. */
    private static final class GatedProvider implements NotificationProvider {
        final AtomicInteger sends = new AtomicInteger();
        final CountDownLatch gate = new CountDownLatch(1);
        volatile boolean hold;
        volatile boolean fail;

        @Override
        public void send(Notification n) {
            sends.incrementAndGet();
            if (hold) {
                try {
                    gate.await(10, TimeUnit.SECONDS);
                } catch (InterruptedException e) {
                    throw new PortException("interrupted", e);
                }
            }
            if (fail) {
                throw new PortException("channel down", null);
            }
        }

        @Override
        public String name() {
            return "gated";
        }
    }

    /** The memory repository with the failures and the race a test asks for. */
    private static final class Faulty implements EventRepository {
        final InMemoryEventRepository inner;
        CyclicBarrier afterLookup;
        boolean staleLookup;
        boolean failReserve;
        boolean failComplete;
        boolean failRelease;
        boolean failLookup;
        boolean failSave;
        /** reserve throws and writes later: during the send, or between the two final writes. */
        boolean lateCommit;
        boolean landsBetweenTheFinishingWrites;
        private Event pending;

        Faulty() {
            this(Clock.systemUTC());
        }

        Faulty(Clock clock) {
            inner = new InMemoryEventRepository(clock);
        }

        @Override
        public void save(Event event) {
            if (failSave) {
                throw new PortException("disk full", null);
            }
            landBefore();
            inner.save(event);
            land();
        }

        private void landBefore() {
            if (!landsBetweenTheFinishingWrites) {
                land();
            }
        }

        /** The store refuses a late reservation if it already has the event. */
        private void land() {
            if (pending != null) {
                inner.reserve(pending, Pipeline.CRITICAL_LEASE);
                pending = null;
            }
        }

        @Override public boolean exists(String id) { return inner.exists(id); }
        @Override public List<Event> listRecent(int limit) { return inner.listRecent(limit); }

        @Override
        public ReservationState lookup(String id) {
            if (failLookup) {
                throw new PortException("database down", null);
            }
            ReservationState state = staleLookup ? ReservationState.ABSENT : inner.lookup(id);
            if (afterLookup != null) {
                try {
                    afterLookup.await(10, TimeUnit.SECONDS);
                } catch (Exception e) {
                    throw new IllegalStateException(e);
                }
            }
            return state;
        }

        @Override
        public ReserveResult reserve(Event event, Duration lease) {
            if (failReserve) {
                throw new PortException("read-only database", null);
            }
            if (lateCommit) {
                pending = event.copy();
                throw new PortException("no answer in time", null);
            }
            return inner.reserve(event, lease);
        }

        @Override
        public void complete(Event event) {
            if (failComplete) {
                throw new PortException("disk full", null);
            }
            landBefore();
            inner.complete(event);
            land();
        }

        @Override
        public void release(Event event) {
            if (failRelease) {
                throw new PortException("database down", null);
            }
            inner.release(event);
        }
    }

    private final GatedProvider provider = new GatedProvider();
    private final Faulty repository = new Faulty();
    private final MemoryDeduper deduper = new MemoryDeduper(Duration.ofMinutes(10), Clock.systemUTC());

    private Pipeline pipeline() {
        return new Pipeline(Fakes.engine(), provider, repository).withDeduper(deduper);
    }

    private static Event critical(String id) {
        return Fakes.event(id, "security_advisory");
    }

    private Event onlyStored() {
        List<Event> all = repository.listRecent(100);
        assertEquals(1, all.size());
        return all.get(0);
    }

    /** Every caller passes lookup before any reserves, so only the atomic reserve can stop a second send. */
    @Test
    void concurrentRedeliveryOfACriticalEventSendsItOnce() throws Exception {
        repository.afterLookup = new CyclicBarrier(CALLERS);
        provider.hold = true;
        Pipeline pipeline = pipeline();
        ExecutorService pool = Executors.newFixedThreadPool(CALLERS);
        CountDownLatch refused = new CountDownLatch(CALLERS - 1);
        try {
            List<Future<Event>> calls = new ArrayList<>();
            for (int i = 0; i < CALLERS; i++) {
                calls.add(pool.submit(() -> {
                    try {
                        return pipeline.handle(critical("c1"));
                    } catch (Pipeline.DeliveryInProgressException e) {
                        refused.countDown();
                        return null;
                    }
                }));
            }
            assertTrue(refused.await(10, TimeUnit.SECONDS), "the others are told to retry while the send runs");
            provider.gate.countDown();
            int delivered = 0;
            for (Future<Event> call : calls) {
                if (call.get(10, TimeUnit.SECONDS) != null) {
                    delivered++;
                }
            }
            assertEquals(1, delivered);
        } finally {
            provider.gate.countDown();
            pool.shutdownNow();
        }
        assertEquals(1, provider.sends.get());
        assertEquals(Status.SENT, onlyStored().getDecisionState().getStatus());
    }

    /** A request that looked before the first one finished: reserve, not lookup, has to refuse it. */
    @Test
    void aReserveThatFindsTheEventDoneAnswersDuplicate() {
        pipeline().handle(critical("c1"));
        repository.staleLookup = true;

        assertThrows(Pipeline.DuplicateDeliveryException.class, () -> pipeline().handle(critical("c1")));

        assertEquals(1, provider.sends.get());
    }

    @Test
    void anEventInFlightAnswersInProgressWithoutSending() {
        repository.inner.reserve(critical("c1"), Duration.ofMinutes(2));

        assertThrows(Pipeline.DeliveryInProgressException.class, () -> pipeline().handle(critical("c1")));

        assertEquals(0, provider.sends.get());
        assertEquals(Status.SENDING, onlyStored().getDecisionState().getStatus());
    }

    @Test
    void aFailedSendReleasesTheReservationSoTheRetrySends() {
        Pipeline pipeline = pipeline();
        provider.fail = true;
        assertThrows(Pipeline.PipelineException.class, () -> pipeline.handle(critical("c1")));
        assertTrue(repository.listRecent(10).isEmpty());

        provider.fail = false;
        Event retried = pipeline.handle(critical("c1"));

        assertEquals(Status.SENT, retried.getDecisionState().getStatus());
        assertEquals(2, provider.sends.get());
        assertEquals(Status.SENT, onlyStored().getDecisionState().getStatus());
    }

    @Test
    void anErrorThrownByTheSendReleasesTooAndCarriesOn() {
        NotificationProvider broken = new NotificationProvider() {
            @Override public void send(Notification n) { throw new AssertionError("boom"); }
            @Override public String name() { return "broken"; }
        };
        Pipeline pipeline = new Pipeline(Fakes.engine(), broken, repository);

        assertThrows(AssertionError.class, () -> pipeline.handle(critical("c1")));

        assertEquals(ReservationState.ABSENT, repository.lookup("c1"));
    }

    @Test
    void aStaleReservationIsTakenOverAndSent() {
        repository.inner.reserve(critical("c1"), Duration.ofMinutes(-1));

        Event sent = pipeline().handle(critical("c1"));

        assertEquals(Status.SENT, sent.getDecisionState().getStatus());
        assertEquals(1, provider.sends.get());
        assertEquals(Status.SENT, onlyStored().getDecisionState().getStatus());
    }

    @Test
    void aReserveThatFailsStillSendsTheAlertAndStoresIt() {
        repository.failReserve = true;

        Event sent = pipeline().handle(critical("c1"));

        assertEquals(Status.SENT, sent.getDecisionState().getStatus());
        assertEquals(1, provider.sends.get());
        assertEquals(Status.SENT, onlyStored().getDecisionState().getStatus());
    }

    @Test
    void aLateReservationCommitStillEndsAsSent() {
        for (boolean between : new boolean[] {false, true}) {
            Faulty store = new Faulty();
            store.lateCommit = true;
            store.landsBetweenTheFinishingWrites = between;

            new Pipeline(Fakes.engine(), provider, store).handle(critical("c1"));

            assertEquals(ReservationState.DONE, store.lookup("c1"), "landed between the writes: " + between);
            assertEquals(Status.SENT, store.listRecent(10).get(0).getDecisionState().getStatus());
        }
    }

    @Test
    void aReserveThatFailsThenASendThatFailsLeavesTheRetryOpen() {
        repository.failReserve = true;
        provider.fail = true;
        Pipeline pipeline = pipeline();
        assertThrows(Pipeline.PipelineException.class, () -> pipeline.handle(critical("c1")));
        assertTrue(repository.listRecent(10).isEmpty());

        provider.fail = false;
        pipeline.handle(critical("c1"));
        assertEquals(2, provider.sends.get());
    }

    @Test
    void aReserveThatFailsAndAStoreThatFailsAnswersAsAFailedSave() {
        repository.failReserve = true;
        repository.failComplete = true;

        assertThrows(Pipeline.PipelineException.class, () -> pipeline().handle(critical("c1")));

        assertEquals(1, provider.sends.get(), "the alert was still sent");
    }

    @Test
    void aFailedCompleteReleasesSoTheRetrySendsAgain() {
        repository.failComplete = true;
        Pipeline pipeline = pipeline();
        assertThrows(Pipeline.PipelineException.class, () -> pipeline.handle(critical("c1")));
        assertEquals(ReservationState.ABSENT, repository.lookup("c1"));

        repository.failComplete = false;
        pipeline.handle(critical("c1"));
        assertEquals(2, provider.sends.get());
    }

    @Test
    void aFailedReleaseLeavesTheReservationForTheLease() {
        repository.failRelease = true;
        provider.fail = true;
        Pipeline pipeline = pipeline();

        assertThrows(Pipeline.PipelineException.class, () -> pipeline.handle(critical("c1")));

        assertThrows(Pipeline.DeliveryInProgressException.class, () -> pipeline.handle(critical("c1")));
        assertEquals(1, provider.sends.get());
    }

    /** Java's twin of Go's TestCriticalReservationKeepsTheInvariant. */
    @Test
    void theReservationKeepsTheSacredInvariant() throws Exception {
        CountingClassifier classifier = new CountingClassifier();
        CountingPreferences preferences = new CountingPreferences();
        preferences.answer = new Adjustment("background", Status.DELAYED, "quiet hours");
        CountingBudget budget = new CountingBudget();
        budget.allow = false;
        CountingOutbox outbox = new CountingOutbox();
        Overrides.Service overrides = new Overrides.Service(new FeedbackStores.MemoryOverrides(), Clock.systemUTC());
        overrides.upsert(new Overrides.Override("", "github", "", "", "never", "sam", "", null));
        Dedup.Deduper saysDuplicate = new Dedup.Deduper() {
            @Override public Dedup.Result check(Event event) {
                return new Dedup.Result("key", "thread", true, "earlier");
            }
            @Override public void forget(String key, String id) { }
        };
        Pipeline pipeline = new Pipeline(Fakes.engine(), provider, repository).withDeduper(saysDuplicate)
                .withClassifier(classifier).withPreferences(preferences).withBudget(budget)
                .withOverrides(overrides).withOutbox(outbox);

        ExecutorService pool = Executors.newFixedThreadPool(CALLERS);
        try {
            List<Future<?>> calls = new ArrayList<>();
            for (int i = 0; i < CALLERS; i++) {
                calls.add(pool.submit(() -> {
                    try {
                        Event out = pipeline.handle(critical("c1"));
                        assertEquals(1, provider.sends.get(), "delivered inline, before handle returned");
                        assertEquals(Status.SENT, out.getDecisionState().getStatus());
                    } catch (Pipeline.DeliveryInProgressException | Pipeline.DuplicateDeliveryException e) {
                        // the others
                    }
                }));
            }
            for (Future<?> call : calls) {
                call.get(10, TimeUnit.SECONDS);
            }
        } finally {
            pool.shutdownNow();
        }

        assertEquals(1, provider.sends.get());
        Event stored = onlyStored();
        assertEquals("critical", stored.getAttentionClass());
        assertEquals(Status.SENT, stored.getDecisionState().getStatus());
        assertEquals("", stored.getMergedInto());
        assertEquals(0, classifier.calls);
        assertEquals(0, preferences.calls);
        assertEquals(0, budget.calls);
        assertEquals(0, outbox.enqueued);
    }

    /** Non-critical events are unchanged: a delivery job is unique on the event and the channel. */
    @Test
    void concurrentRedeliveryOfAStandardEventQueuesItOnce() throws Exception {
        repository.afterLookup = new CyclicBarrier(CALLERS);
        MemoryStores.Deliveries jobs = new MemoryStores.Deliveries();
        Targets targets = new Targets(List.of("team@example.com"), null, null);
        Pipeline pipeline = new Pipeline(Fakes.engine(), provider, repository)
                .withOutbox(new QueueOutbox(jobs, targets, Map.of("standard", List.of("email")), Clock.systemUTC()));
        ExecutorService pool = Executors.newFixedThreadPool(CALLERS);
        try {
            List<Future<Event>> calls = new ArrayList<>();
            for (int i = 0; i < CALLERS; i++) {
                calls.add(pool.submit(() -> pipeline.handle(Fakes.pullRequest("s1", 1))));
            }
            for (Future<Event> call : calls) {
                call.get(10, TimeUnit.SECONDS);
            }
        } finally {
            pool.shutdownNow();
        }
        assertEquals(1, jobs.list(100).size());
        assertEquals(0, provider.sends.get(), "nothing standard is sent inline");
        onlyStored();
    }

    /**
     * The one case where two sends run at once: the first outlives its lease. Its failure releases the row the second
     * send holds, so the second stores nothing. The alert still went out, and a retry sends it again.
     */
    @Test
    void aSendThatOutlivesItsLeaseNeverLosesTheAlert() throws Exception {
        Instant[] now = {Instant.parse("2026-01-02T03:00:00Z")};
        Clock clock = new Clock() {
            @Override public ZoneId getZone() { return ZoneOffset.UTC; }
            @Override public Clock withZone(ZoneId zone) { return this; }
            @Override public Instant instant() { return now[0]; }
        };
        Faulty store = new Faulty(clock);
        AtomicInteger sends = new AtomicInteger();
        AtomicInteger delivered = new AtomicInteger();
        CountDownLatch[] started = {new CountDownLatch(1), new CountDownLatch(1)};
        CountDownLatch[] finish = {new CountDownLatch(1), new CountDownLatch(1)};
        NotificationProvider slow = new NotificationProvider() {
            @Override public void send(Notification n) {
                int call = sends.getAndIncrement();
                if (call < 2) {
                    started[call].countDown();
                    try {
                        finish[call].await(10, TimeUnit.SECONDS);
                    } catch (InterruptedException e) {
                        throw new PortException("interrupted", e);
                    }
                }
                if (call == 0) {
                    throw new PortException("channel down", null);
                }
                delivered.incrementAndGet();
            }
            @Override public String name() { return "slow"; }
        };
        Pipeline pipeline = new Pipeline(Fakes.engine(), slow, store);
        ExecutorService pool = Executors.newFixedThreadPool(2);
        try {
            Future<Event> first = pool.submit(() -> pipeline.handle(critical("c1")));
            assertTrue(started[0].await(10, TimeUnit.SECONDS));
            now[0] = now[0].plus(Pipeline.CRITICAL_LEASE).plusSeconds(1);
            Future<Event> second = pool.submit(() -> pipeline.handle(critical("c1")));
            assertTrue(started[1].await(10, TimeUnit.SECONDS), "the stale reservation is taken over");

            finish[0].countDown();
            ExecutionException failed = assertThrows(ExecutionException.class, () -> first.get(10, TimeUnit.SECONDS));
            assertTrue(failed.getCause() instanceof Pipeline.PipelineException);
            finish[1].countDown();
            assertEquals(Status.SENT, second.get(10, TimeUnit.SECONDS).getDecisionState().getStatus());
        } finally {
            finish[0].countDown();
            finish[1].countDown();
            pool.shutdownNow();
        }
        assertEquals(1, delivered.get());
        if (store.listRecent(10).isEmpty()) {
            pipeline.handle(critical("c1"));
            assertEquals(2, delivered.get(), "nothing was stored, so the retry sends");
        }
        assertEquals(Status.SENT, store.listRecent(10).get(0).getDecisionState().getStatus());
    }

    /** Owner decision A1 (2026-12-28): a failed duplicate read does not stop a critical event. */
    @Test
    void aFailedLookupOfACriticalEventSendsItOnce() {
        repository.failLookup = true;
        Pipeline pipeline = pipeline();

        Event sent = pipeline.handle(critical("c1"));

        assertEquals(Status.SENT, sent.getDecisionState().getStatus());
        assertThrows(Pipeline.DuplicateDeliveryException.class, () -> pipeline.handle(critical("c1")));
        assertEquals(1, provider.sends.get());
        assertEquals(Status.SENT, onlyStored().getDecisionState().getStatus());
    }

    @Test
    void aFailedLookupWithAHeldReservationSendsNothing() {
        repository.inner.reserve(critical("c1"), Pipeline.CRITICAL_LEASE);
        repository.failLookup = true;

        assertThrows(Pipeline.DeliveryInProgressException.class, () -> pipeline().handle(critical("c1")));

        assertEquals(0, provider.sends.get());
    }

    @Test
    void aFailedLookupOfAStandardEventAnswersAnError() {
        repository.failLookup = true;

        assertThrows(PortException.class, () -> pipeline().handle(Fakes.pullRequest("s1", 1)),
                "an error, never \"duplicate\"");

        assertEquals(0, provider.sends.get());
        assertTrue(repository.listRecent(10).isEmpty());
    }

    @Test
    void aFailedSaveAfterAFailedReserveAnswersAnError() {
        repository.failReserve = true;
        repository.failSave = true;
        Pipeline pipeline = pipeline();

        assertThrows(Pipeline.PipelineException.class, () -> pipeline.handle(critical("c1")));
        assertThrows(Pipeline.PipelineException.class, () -> pipeline.handle(critical("c1")));

        assertEquals(2, provider.sends.get(), "nothing was stored, so the retry sends again");
        assertTrue(repository.listRecent(10).isEmpty());
    }

    @Test
    void aFailedCompleteAfterSaveKeepsTheEventSent() {
        repository.failReserve = true;
        repository.failComplete = true;
        Pipeline pipeline = pipeline();

        assertThrows(Pipeline.PipelineException.class, () -> pipeline.handle(critical("c1")));

        assertEquals(Status.SENT, onlyStored().getDecisionState().getStatus());
        assertThrows(Pipeline.DuplicateDeliveryException.class, () -> pipeline.handle(critical("c1")));
        assertEquals(1, provider.sends.get());
    }
}
