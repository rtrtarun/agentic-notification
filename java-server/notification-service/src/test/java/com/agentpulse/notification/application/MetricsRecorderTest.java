package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.infrastructure.DigestStores;
import com.agentpulse.notification.infrastructure.MemoryStores;
import com.agentpulse.notification.infrastructure.Metrics;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Each place that records a count: the pipeline, the dispatcher and the digest generator. */
class MetricsRecorderTest {
    private final Metrics metrics = new Metrics();
    private final Fakes.RecordingProvider provider = new Fakes.RecordingProvider(new ArrayList<>());
    private final Fakes.RecordingRepository repository = new Fakes.RecordingRepository(new ArrayList<>());
    private final Fakes.CountingBudget budget = new Fakes.CountingBudget();
    private final Fakes.CountingOutbox outbox = new Fakes.CountingOutbox();

    private Pipeline pipeline() {
        return new Pipeline(Fakes.engine(), provider, repository)
                .withBudget(budget)
                .withOutbox(outbox)
                .withRecorder(metrics);
    }

    private void assertCount(String series, long value) {
        String text = metrics.scrape().text();
        assertTrue(text.contains("\n" + series + " " + value + "\n"), "want " + series + " " + value + " in:\n" + text);
    }

    @Test
    void thePipelineCountsDecisionsBudgetChecksAndInlineSends() {
        Pipeline pipeline = pipeline();
        pipeline.handle(Fakes.event("c1", "security_advisory"));
        pipeline.handle(Fakes.pullRequest("s1", 1));
        budget.allow = false;
        pipeline.handle(Fakes.pullRequest("s2", 2));
        budget.fail = true;
        pipeline.handle(Fakes.pullRequest("s3", 3));
        assertThrows(Pipeline.DuplicateDeliveryException.class, () -> pipeline.handle(Fakes.pullRequest("s1", 1)));
        provider.fail = true;
        assertThrows(Pipeline.PipelineException.class, () -> pipeline.handle(Fakes.event("c2", "security_advisory")));

        assertCount("attention_decisions_total{class=\"critical\",status=\"sent\"}", 1);
        assertCount("attention_decisions_total{class=\"standard\",status=\"queued\"}", 2);
        assertCount("attention_decisions_total{class=\"standard\",status=\"budget_exceeded\"}", 1);
        assertCount("attention_budget_checks_total{result=\"allowed\"}", 1);
        assertCount("attention_budget_checks_total{result=\"exceeded\"}", 1);
        assertCount("attention_budget_checks_total{result=\"unavailable\"}", 1);
        assertCount("delivery_inline_total{result=\"sent\"}", 1);
        assertCount("delivery_inline_total{result=\"failed\"}", 1);
    }

    @Test
    void theDispatcherCountsSentRetryDeadAndCappedJobs() {
        MemoryStores.Deliveries store = new MemoryStores.Deliveries();
        Targets targets = new Targets(List.of("a@x.com"), List.of("https://hooks.slack.com/services/T/B/X"), null);
        NotificationProvider ok = new NotificationProvider() {
            @Override public void send(Ports.Notification n) { }
            @Override public String name() { return "ok"; }
        };
        NotificationProvider down = new NotificationProvider() {
            @Override public void send(Ports.Notification n) { throw new Ports.PortException("down", null); }
            @Override public String name() { return "down"; }
        };
        Instant now = Instant.parse("2026-03-01T12:00:00Z");
        Clock clock = Clock.fixed(now, ZoneOffset.UTC);
        store.enqueue(Delivery.Job.pending("e1", "email", "standard", "t", "m", "g", now));
        store.enqueue(Delivery.Job.pending("e2", "slack", "standard", "t", "m", "g", now));
        store.enqueue(Delivery.Job.pending("e3", "pager", "standard", "t", "m", "g", now));
        Dispatcher dispatcher = new Dispatcher(store, targets, Map.<String, NotificationProvider>of("email", ok, "slack", down),
                clock, 5, Duration.ofSeconds(30)).withDailyCap("email", 1).withRecorder(metrics);
        dispatcher.runOnce();
        store.enqueue(Delivery.Job.pending("e4", "email", "standard", "t", "m", "g", now));
        dispatcher.runOnce();

        assertCount("delivery_jobs_total{channel=\"email\",result=\"sent\"}", 1);
        assertCount("delivery_jobs_total{channel=\"slack\",result=\"retry\"}", 1);
        assertCount("delivery_jobs_total{channel=\"other\",result=\"dead\"}", 1);
        assertCount("delivery_capped_total{channel=\"email\"}", 1);
        assertCount("delivery_jobs_total{channel=\"email\",result=\"dead\"}", 1);
        assertEquals(Map.of("pending", 1, "dead", 2), store.depth(), "sent jobs are not part of the depth");
    }

    @Test
    void aThrowingRecorderNeverLeavesASentJobToBeSentAgain() {
        MemoryStores.Deliveries store = new MemoryStores.Deliveries();
        NotificationProvider ok = new NotificationProvider() {
            @Override public void send(Ports.Notification n) { }
            @Override public String name() { return "ok"; }
        };
        Instant now = Instant.parse("2026-03-01T12:00:00Z");
        store.enqueue(Delivery.Job.pending("e1", "email", "standard", "t", "m", "g", now));
        new Dispatcher(store, new Targets(List.of("a@x.com"), null, null), Map.of("email", ok),
                Clock.fixed(now, ZoneOffset.UTC), 5, Duration.ofSeconds(30))
                .withRecorder(new Ports.Recorder() {
                    @Override public void deliveryAttempted(String channel, String result) {
                        throw new IllegalStateException("counter broken");
                    }
                }).runOnce();
        assertEquals(Map.of("sent", 1), store.counts());
    }

    @Test
    void theGeneratorCountsEveryStoredDigestAndItsEvents() {
        List<Event> events = new ArrayList<>();
        Digests.Generator generator = new Digests.Generator(() -> events, new DigestStores.Memory(), null, new Heuristic(),
                Clock.systemUTC()).withRecorder(metrics);
        generator.generate("test");
        assertCount("attention_digests_total", 0);

        pipeline().handle(Fakes.event("b1", "star"));
        outbox.routedBackground = false;
        Event held = pipeline().handle(Fakes.event("b2", "star"));
        held.setCreatedAt(Instant.now().minusSeconds(5));
        events.add(held);
        generator.generate("test");
        assertCount("attention_digests_total", 1);
        assertCount("attention_digest_events_total", 1);
    }
}
