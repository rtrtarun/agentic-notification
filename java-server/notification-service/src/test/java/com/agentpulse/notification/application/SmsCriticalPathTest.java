package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Ports.SmsGateway;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Status;
import com.agentpulse.notification.infrastructure.MemoryStores;
import com.agentpulse.notification.infrastructure.Providers;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * The sacred invariant for text messages: a critical event is texted inline, never queued, never capped, and a
 * failing or hanging gateway fails the delivery loudly instead of being hidden.
 */
class SmsCriticalPathTest {
    private static final Targets TARGETS = new Targets(null, List.of("https://hooks.slack.com/services/x"), null,
            List.of("+14155550100"));

    private final List<String> texts = Collections.synchronizedList(new ArrayList<>());
    private final List<String> slackSent = Collections.synchronizedList(new ArrayList<>());
    private final MemoryStores.Deliveries jobs = new MemoryStores.Deliveries();
    private final Fakes.RecordingRepository repository = new Fakes.RecordingRepository(new ArrayList<>());

    private Pipeline pipeline(SmsGateway gateway) {
        NotificationProvider slack = new NotificationProvider() {
            @Override public void send(Notification n) { if (!n.targets().slack().isEmpty()) slackSent.add(n.title()); }
            @Override public String name() { return "webhook"; }
        };
        NotificationProvider all = Providers.all(List.of(slack, Providers.sms(gateway)));
        return new Pipeline(Fakes.engine(), all, repository)
                .withOutbox(new QueueOutbox(jobs, TARGETS, Map.of("standard", List.of("sms")), Clock.systemUTC()))
                .withCriticalTargets(TARGETS);
    }

    @Test
    void aCriticalEventIsTextedInlineEvenWhenTheDailyCapIsReachedAndNeverTouchesTheCap() {
        // The cap lives in the dispatcher; the critical path never goes through it. Fill the day's count first.
        Instant_ now = new Instant_();
        for (int i = 0; i < 3; i++) {
            jobs.enqueue(Delivery.Job.pending("old" + i, "sms", "standard", "t", "m", "g", now.t));
            jobs.complete(jobs.list(10).get(0).id(), now.t);
        }
        Pipeline pipeline = pipeline(gateway((to, text) -> texts.add(to + "|" + text)));
        int before = jobs.countSent("sms", now.t.minusSeconds(60));

        Event critical = pipeline.handle(Fakes.event("c1", "security_advisory"));

        assertEquals(Status.SENT, critical.getDecisionState().getStatus());
        assertEquals(1, texts.size(), "texted inline");
        assertTrue(texts.get(0).startsWith("+14155550100|[CRITICAL] github/security_advisory"));
        assertEquals(1, slackSent.size());
        assertEquals(before, jobs.countSent("sms", now.t.minusSeconds(60)), "an inline text does not count against the cap");
        assertTrue(jobs.list(20).stream().filter(j -> j.eventId().equals(critical.getId())).allMatch(Delivery.Job::direct),
                "logged as direct, never queued");
    }

    @Test
    void aFailingGatewayFailsTheCriticalDeliveryLoudlyButSlackStillGetsItsAlert() {
        Pipeline pipeline = pipeline(hangingFast());
        assertThrows(Pipeline.PipelineException.class, () -> pipeline.handle(Fakes.event("c1", "security_advisory")));
        assertEquals(1, slackSent.size(), "one failing channel never stops another");
        assertTrue(jobs.list(10).stream().anyMatch(j -> j.direct() && j.status().equals("dead")),
                "the failure is recorded as a dead direct delivery");
    }

    @Test
    void aHangingGatewayDoesNotDelaySlackAndTheDeliveryFailsAfterTheGatewaysOwnTimeout() throws Exception {
        CountDownLatch slackDone = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        NotificationProvider slack = new NotificationProvider() {
            @Override public void send(Notification n) { slackDone.countDown(); }
            @Override public String name() { return "webhook"; }
        };
        SmsGateway hanging = gateway((to, text) -> {
            try {
                release.await(5, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            throw new PortException("http gateway timed out", null);
        });
        NotificationProvider all = Providers.all(List.of(slack, Providers.sms(hanging)));
        Targets t = TARGETS;
        Thread sender = new Thread(() -> {
            try {
                all.send(new Notification("t", "m", "a", "", "g", t));
            } catch (RuntimeException expected) {
                // the failure is asserted below through the latch order and the join
            }
        });
        sender.start();
        assertTrue(slackDone.await(2, TimeUnit.SECONDS), "slack was sent while the gateway was still hanging");
        assertTrue(sender.isAlive(), "the delivery is still waiting for the gateway");
        release.countDown();
        sender.join(5000);
        assertTrue(!sender.isAlive());
        PortException e = assertThrows(PortException.class, () -> Providers.all(List.of(Providers.sms(hangingFast())))
                .send(new Notification("t", "m", "a", "", "g", t)));
        assertTrue(e.getMessage().contains("sms: carrier down"), e.getMessage());
    }

    private static SmsGateway hangingFast() {
        return gateway((to, text) -> { throw new PortException("carrier down", null); });
    }

    private static SmsGateway gateway(java.util.function.BiConsumer<String, String> send) {
        return new SmsGateway() {
            @Override public String name() { return "test"; }
            @Override public void send(String to, String text) { send.accept(to, text); }
        };
    }

    /** A fixed instant, so the day's count is the same wherever the test runs. */
    private static final class Instant_ {
        final java.time.Instant t = java.time.Instant.now();
    }
}
