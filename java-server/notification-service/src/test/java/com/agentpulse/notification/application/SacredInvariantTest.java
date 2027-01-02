package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Fakes.CountingBudget;
import com.agentpulse.notification.application.Fakes.CountingClassifier;
import com.agentpulse.notification.application.Fakes.CountingOutbox;
import com.agentpulse.notification.application.Fakes.CountingPreferences;
import com.agentpulse.notification.application.Fakes.RecordingProvider;
import com.agentpulse.notification.application.Fakes.RecordingRepository;
import com.agentpulse.notification.application.Ports.Adjustment;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Rule;
import com.agentpulse.notification.domain.Status;
import com.agentpulse.notification.infrastructure.Config;
import com.agentpulse.notification.infrastructure.MemoryStores;
import com.agentpulse.notification.infrastructure.Metrics;
import com.agentpulse.notification.infrastructure.PinnedWebhookPoster;
import com.agentpulse.notification.infrastructure.Providers;
import com.agentpulse.notification.interfaces.HttpApi;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.Test;

import java.net.URI;
import javax.net.ssl.SSLSocketFactory;
import java.net.ConnectException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Clock;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTimeoutPreemptively;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

/**
 * The sacred invariant, one independent test per guarantee. Every test arms every non-critical mechanism so it
 * would change a critical event if the pipeline ever let it: a classifier that demotes everything, preferences
 * that mute everything, a budget that denies everything, a queue, and a deduper. A critical event must be
 * decided by its rule alone and delivered inline.
 */
class SacredInvariantTest {
    /** Stops a broken build from hanging. Long enough that machine load never reaches it. */
    private static final Duration HANG_GUARD = Duration.ofSeconds(30);
    /** Longer than every {@link #HANG_GUARD} wait, so a stuck scrape ends only when the test lets it. */
    private static final Duration STUCK_GAUGE_TIMEOUT = HANG_GUARD.multipliedBy(4);
    private final List<String> order = new ArrayList<>();
    private final RecordingProvider provider = new RecordingProvider(order);
    private final RecordingRepository repository = new RecordingRepository(order);
    private final CountingClassifier classifier = new CountingClassifier();
    private final CountingPreferences preferences = new CountingPreferences();
    private final CountingBudget budget = new CountingBudget();
    private final CountingOutbox outbox = new CountingOutbox();

    /** A pipeline with everything armed against a critical event. */
    private Pipeline armed() {
        return armed(provider);
    }

    /** The same, with another provider for the inline send. */
    private Pipeline armed(NotificationProvider inline) {
        preferences.answer = new Adjustment("background", Status.DELAYED, "quiet hours");
        budget.allow = false;
        return new Pipeline(Fakes.engine(), inline, repository)
                .withDeduper(new MemoryDeduper(Duration.ofMinutes(10), Clock.systemUTC()))
                .withClassifier(classifier)
                .withPreferences(preferences)
                .withBudget(budget)
                .withOutbox(outbox);
    }

    /** Milestone 47b: the agent footer rule for account mail must not change the text of a critical email. */
    @Test
    void criticalMailKeepsAgentFooter() throws Exception {
        try (FakeSmtp smtp = new FakeSmtp()) {
            NotificationProvider email = Providers.email(new Providers.Smtp("127.0.0.1", smtp.port(), "", "",
                    "noreply@example.test", false));
            Event sent = armed(email).withCriticalTargets(new Targets(List.of("ops@example.test"), null, null, null))
                    .handle(Fakes.event("f1", "security_advisory"));
            assertEquals(Status.SENT, sent.getDecisionState().getStatus());
            String transcript = smtp.transcript().get(10, TimeUnit.SECONDS);
            assertTrue(transcript.contains("Agent: attention-orchestration"), transcript);
            assertTrue(transcript.contains("Group: " + sent.getSource()), transcript);
            assertTrue(transcript.contains("Subject: [CRITICAL] github/security_advisory"), transcript);
        }
    }

    /** Milestone 47b: a full account mail queue, with a blocked mailer, does not delay a critical event. */
    @Test
    void criticalDeliveryIgnoresAccountMailQueue() throws InterruptedException {
        CountDownLatch blocked = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        MailSender sender = new MailSender((to, subject, text) -> { });
        try {
            sender.enqueue("test", () -> {
                blocked.countDown();
                release.await();
            });
            assertTrue(blocked.await(5, TimeUnit.SECONDS), "the sender is blocked");
            for (int i = 0; i < MailSender.QUEUE_SIZE + 5; i++) {
                sender.enqueue("test", () -> { }); // the queue fills, and the rest is dropped
            }
            Event event = assertTimeoutPreemptively(Duration.ofSeconds(5),
                    () -> armed().handle(Fakes.event("q1", "security_advisory")));
            assertEquals(Status.SENT, event.getDecisionState().getStatus());
            assertEquals(1, provider.sent.size(), "delivered inline while the account mail queue is full");
            assertEquals(0, classifier.calls);
            assertEquals(0, budget.calls);
        } finally {
            release.countDown();
            sender.close();
        }
    }

    /** Milestone 43a: retention has its own thread; a purge that never ends delays no critical event. */
    @Test
    void aPurgeThatBlocksDoesNotDelayACriticalEvent() throws InterruptedException {
        CountDownLatch purging = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        Retention retention = new Retention(cutoff -> {
            purging.countDown();
            try {
                release.await();
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            return 0;
        }, Duration.ofDays(90), Clock.systemUTC());
        retention.start();
        try {
            assertTrue(purging.await(5, TimeUnit.SECONDS), "the purge is running");
            Event event = assertTimeoutPreemptively(Duration.ofSeconds(5),
                    () -> armed().handle(Fakes.event("p1", "security_advisory")));
            assertEquals(Status.SENT, event.getDecisionState().getStatus());
            assertEquals(1, provider.sent.size(), "delivered inline while the purge still runs");
        } finally {
            release.countDown();
            retention.stop();
        }
    }

    /** Milestone 42b: counters count, they never decide. */
    @Test
    void aCriticalEventIsDeliveredAndStoredTheSameWithAndWithoutMetrics() {
        Event plain = armed().handle(Fakes.event("m1", "security_advisory"));
        Notification plainSent = provider.sent.get(0);
        order.clear();
        repository.saved.clear();
        provider.sent.clear();

        Metrics metrics = new Metrics();
        Event counted = armed().withRecorder(metrics).handle(Fakes.event("m1", "security_advisory"));

        assertEquals(plainSent, provider.sent.get(0));
        assertEquals(List.of("deliver", "save"), order);
        assertEquals(plain.getAttentionClass(), counted.getAttentionClass());
        assertEquals(plain.getDecisionState().getStatus(), counted.getDecisionState().getStatus());
        assertEquals(plain.getDecisionState().getReason(), counted.getDecisionState().getReason());
        assertEquals(plain.getDedupKey(), counted.getDedupKey());
        assertEquals(plain.getThreadId(), counted.getThreadId());
        assertEquals("", counted.getMergedInto());
        assertEquals(0, budget.calls, "the budget is never consulted for a critical event");
        String text = metrics.scrape().text();
        for (String result : new String[] {"allowed", "exceeded", "unavailable"}) {
            assertTrue(text.contains("attention_budget_checks_total{result=\"" + result + "\"} 0\n"), text);
        }
        assertTrue(text.contains("delivery_inline_total{result=\"sent\"} 1\n"), text);
    }

    private static Ports.Recorder throwingRecorder() {
        return new Ports.Recorder() {
            private void fail() {
                throw new IllegalStateException("counter broken");
            }

            @Override public void notificationAccepted() { fail(); }
            @Override public void decided(String attentionClass, String status) { fail(); }
            @Override public void budgetChecked(String result) { fail(); }
            @Override public void inlineDelivered(boolean ok) { fail(); }
            @Override public void digestStored(int events) { fail(); }
            @Override public void deliveryAttempted(String channel, String result) { fail(); }
            @Override public void deliveryCapped(String channel) { fail(); }
        };
    }

    @Test
    void aThrowingRecorderStillStoresACriticalEvent() {
        Event out = armed().withRecorder(throwingRecorder()).handle(Fakes.event("t1", "security_advisory"));

        assertEquals(Status.SENT, out.getDecisionState().getStatus());
        assertEquals(1, provider.sent.size());
        assertEquals(1, repository.saved.size());
        assertEquals(List.of("deliver", "save"), order);
    }

    @Test
    void aFailedCriticalSendBehavesTheSameWithMetrics() {
        List<String> messages = new ArrayList<>();
        for (Ports.Recorder recorder : new Ports.Recorder[] {Ports.Recorder.NONE, new Metrics(), throwingRecorder()}) {
            order.clear();
            repository.saved.clear();
            provider.sent.clear();
            Pipeline pipeline = armed().withRecorder(recorder);
            provider.fail = true;
            Pipeline.PipelineException failure = assertThrows(Pipeline.PipelineException.class,
                    () -> pipeline.handle(Fakes.event("f1", "security_advisory")));
            messages.add(failure.getMessage());
            assertTrue(repository.saved.isEmpty(), "a failed send saves nothing");

            provider.fail = false;
            Event retried = pipeline.handle(Fakes.event("f1", "security_advisory"));
            assertEquals(Status.SENT, retried.getDecisionState().getStatus());
            assertEquals("", retried.getMergedInto());
            assertEquals(1, provider.sent.size());
            assertEquals(1, repository.saved.size());
        }
        assertEquals(1, messages.stream().distinct().count(), messages.toString());
    }

    /**
     * A scrape that waits on the queue read must not hold up a critical webhook. The test holds the read with a latch
     * and gives the scrape a gauge time-out that is longer than every wait below, so the scrape cannot end before the
     * latch opens. A webhook that waited for the scrape would then reach its own time-out and fail. The generous
     * time-outs only stop a broken build from hanging; they do not measure speed, so machine load cannot fail the test.
     */
    @Test
    void aScrapeStuckOnTheQueueDoesNotDelayACriticalEvent() throws Exception {
        CountDownLatch reading = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        Metrics metrics = new Metrics(STUCK_GAUGE_TIMEOUT).withQueueDepth(() -> {
            reading.countDown();
            try {
                release.await();
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            return Map.of();
        });
        Config config = Config.load(Map.of("API_KEY", "k", "ALLOW_UNSIGNED_WEBHOOKS", "true"));
        PolicyEngine engine = Fakes.engine();
        HttpServer server = new HttpApi(config, armed().withRecorder(metrics), repository,
                new Notify.Service(config.notifyLimits(), provider),
                new RulesService(new MemoryStores.Rules(), engine, List.of()), new MemoryStores.Deliveries(),
                Clock.systemUTC()).withMetrics(metrics).start(0);
        try {
            HttpClient client = HttpClient.newHttpClient();
            String base = "http://localhost:" + server.getAddress().getPort();
            var scrape = client.sendAsync(HttpRequest.newBuilder(URI.create(base + "/metrics")).header("X-API-Key", "k")
                    .build(), HttpResponse.BodyHandlers.ofString());
            assertTrue(reading.await(HANG_GUARD.toSeconds(), TimeUnit.SECONDS), "the scrape must be inside the queue read");

            HttpRequest webhook = HttpRequest.newBuilder(URI.create(base + "/webhooks/github"))
                    .header("X-GitHub-Event", "security_advisory").header("X-GitHub-Delivery", "slow-scrape-1")
                    .timeout(HANG_GUARD)
                    .POST(HttpRequest.BodyPublishers.ofString("{}")).build();
            assertEquals(202, client.send(webhook, HttpResponse.BodyHandlers.ofString()).statusCode());
            assertFalse(scrape.isDone(), "the critical event was answered while the scrape still waited");
            assertEquals(1, provider.sent.size());

            release.countDown();
            assertEquals(200, scrape.get(HANG_GUARD.toSeconds(), TimeUnit.SECONDS).statusCode());
        } finally {
            release.countDown();
            server.stop(0);
        }
    }

    /** Milestone 39a: an agent's word is data. Only a rule makes its step critical, and then nothing else touches it. */
    @Test
    void anAgentCannotDeclareItsOwnStepCriticalAndARuleMadeCriticalStepIsUntouched() {
        Event said = armed().handle(AgentEvents.normalize(new AgentEvents.Input("a1", null, "tool.call.failed", null, "run",
                null, "bot", "critical", null, null)));
        assertFalse(said.isCritical(), "severity critical without a rule is not critical");
        assertTrue(provider.sent.isEmpty(), "and it is not delivered inline");

        Rule byRule = new Rule("r", "agent critical", "", new Rule.Condition("agent", "", "",
                List.of(new com.agentpulse.notification.domain.Predicate("severity", "eq", "critical"))),
                new Rule.Outcome("critical", "the agent reported a critical step", false), false, false);
        int classified = classifier.calls;
        Pipeline pipeline = new Pipeline(new PolicyEngine(List.of(byRule)), provider, repository)
                .withDeduper(new MemoryDeduper(Duration.ofMinutes(10), Clock.systemUTC()))
                .withClassifier(classifier).withPreferences(preferences).withBudget(budget).withOutbox(outbox);
        Event first = pipeline.handle(AgentEvents.normalize(new AgentEvents.Input("a2", null, "tool.call.failed", null, "run",
                null, "bot", "critical", null, null)));
        Event repeat = pipeline.handle(AgentEvents.normalize(new AgentEvents.Input("a3", null, "tool.call.failed", null, "run",
                null, "bot", "critical", null, null)));
        assertEquals("critical", first.getAttentionClass());
        assertEquals(Status.SENT, first.getDecisionState().getStatus());
        assertEquals(Status.SENT, repeat.getDecisionState().getStatus(), "an identical critical step is never merged");
        assertEquals(classified, classifier.calls, "a critical step never reaches the classifier");
        assertEquals(2, provider.sent.size(), "both critical steps were delivered inline");
    }

    /**
     * Milestone 39c: spans go to a bounded buffer, so a collector that never answers cannot hold up inline critical
     * delivery; spans are dropped instead.
     */
    @Test
    void aCollectorThatHangsNeverDelaysACriticalEvent() throws Exception {
        java.util.concurrent.CountDownLatch release = new java.util.concurrent.CountDownLatch(1);
        com.sun.net.httpserver.HttpServer collector = com.sun.net.httpserver.HttpServer.create(new java.net.InetSocketAddress("127.0.0.1", 0), 0);
        collector.createContext("/", x -> {
            try {
                release.await();
            } catch (InterruptedException ignored) {
                Thread.currentThread().interrupt();
            }
            x.close();
        });
        collector.setExecutor(java.util.concurrent.Executors.newCachedThreadPool());
        collector.start();
        com.agentpulse.notification.infrastructure.OtlpExporter exporter = new com.agentpulse.notification.infrastructure.OtlpExporter(
                new com.agentpulse.notification.infrastructure.OtlpExporter.Settings("http://127.0.0.1:" + collector.getAddress().getPort(),
                        java.util.Map.of(), "svc", 1, 4), "test");
        exporter.start();
        try {
            Pipeline pipeline = armed().withTracer(new Telemetry.Tracer(Clock.systemUTC(), exporter));
            // The collector stays stuck on the latch until the events end. An event that waited for the collector
            // would never end, so the guard time-out fails the test. The guard does not measure speed, so machine
            // load cannot fail the test.
            java.util.concurrent.ExecutorService sender = java.util.concurrent.Executors.newSingleThreadExecutor();
            try {
                java.util.concurrent.Future<?> sent = sender.submit(() -> {
                    for (int i = 0; i < 20; i++) {
                        Event result = pipeline.handle(Fakes.event("c" + i, "security_advisory"));
                        assertEquals(Status.SENT, result.getDecisionState().getStatus());
                    }
                });
                try {
                    sent.get(HANG_GUARD.toSeconds(), TimeUnit.SECONDS);
                } catch (java.util.concurrent.TimeoutException e) {
                    fail("20 critical events must not wait for the collector");
                }
            } finally {
                release.countDown();
                sender.shutdownNow();
            }
            assertEquals(20, provider.sent.size(), "every critical event was delivered inline");
            assertTrue(exporter.stats()[1] > 0, "the full buffer drops spans rather than waiting");
        } finally {
            release.countDown();
            exporter.shutdown(Duration.ofMillis(100));
            collector.stop(0);
        }
    }

    /** PostgreSQL refuses U+0000, so it is removed before the rules, delivery and storage see the event. */
    @Test
    void aCriticalEventWithNulCharactersIsDeliveredAndStored() {
        Rule byRule = new Rule("r", "database down", "", new Rule.Condition("agent", "", "",
                List.of(new com.agentpulse.notification.domain.Predicate("title", "eq", "Database down"))),
                new Rule.Outcome("critical", "the database is down", false), false, false);
        Pipeline pipeline = new Pipeline(new PolicyEngine(List.of(byRule)), provider, repository)
                .withDeduper(new MemoryDeduper(Duration.ofMinutes(10), Clock.systemUTC()))
                .withClassifier(classifier).withPreferences(preferences).withBudget(budget).withOutbox(outbox);

        Event result = pipeline.handle(new Event("nul-1", "ag\0ent", "agent.al\0arm", "acme/\0api",
                new java.util.LinkedHashMap<>(java.util.Map.of("ti\0tle", "Database\0 down"))));

        assertEquals("critical", result.getAttentionClass());
        assertEquals(Status.SENT, result.getDecisionState().getStatus());
        assertEquals(List.of("deliver", "save"), order, "delivered inline, before it is stored");
        assertEquals("[CRITICAL] agent/agent.alarm", provider.sent.get(0).title());
        assertTrue(provider.sent.get(0).message().contains("Repository: acme/api"));
        assertEquals(java.util.Map.of("title", "Database down"), repository.saved.get(0).getPayload());
    }

    @Test
    void criticalEventsNeverReachTheClassifier() {
        Event result = armed().handle(Fakes.event("c1", "security_advisory"));

        assertEquals("critical", result.getAttentionClass());
        assertEquals(0, classifier.calls, "a critical event must never be sent to AI");
        assertEquals("", result.getDecisionState().getModelVersion());
    }

    @Test
    void criticalEventsAreNeverMergedByDedup() {
        Pipeline pipeline = armed();
        Event first = pipeline.handle(Fakes.event("c1", "security_advisory"));
        Event repeat = pipeline.handle(Fakes.event("c2", "security_advisory"));

        assertEquals(Status.SENT, first.getDecisionState().getStatus());
        assertEquals(Status.SENT, repeat.getDecisionState().getStatus(), "an identical critical event is not a duplicate");
        assertEquals("", repeat.getMergedInto());
        assertEquals(2, provider.sent.size(), "both were delivered");
        assertFalse(repeat.getDedupKey().isEmpty(), "it is still tagged and threaded");
    }

    @Test
    void criticalEventsAreNeverMutedOrDelayedByPreferences() {
        Event result = armed().handle(Fakes.event("c1", "security_advisory"));

        assertEquals("critical", result.getAttentionClass(), "quiet hours must not demote it");
        assertEquals(Status.SENT, result.getDecisionState().getStatus());
        assertEquals(0, preferences.calls, "preferences are not even consulted");
    }

    @Test
    void criticalEventsAreNeverCountedOrHeldByTheBudget() {
        Event result = armed().handle(Fakes.event("c1", "security_advisory"));

        assertEquals(Status.SENT, result.getDecisionState().getStatus());
        assertEquals(0, budget.calls, "a critical event does not use up the budget, and a spent budget cannot hold it");
    }

    @Test
    void criticalEventsAreDeliveredInlineAndNeverQueued() {
        Pipeline pipeline = armed();
        Event result = pipeline.handle(Fakes.event("c1", "security_advisory"));

        assertEquals(0, outbox.enqueued, "a critical event never waits in a queue");
        assertEquals(1, outbox.direct, "it is only logged next to the queued ones, after the inline delivery");
        assertEquals(1, provider.sent.size());
        assertEquals(List.of("deliver", "save"), order, "delivered before it is stored, in the same call");
        assertEquals(Status.SENT, result.getDecisionState().getStatus());

        // If delivery fails, the failure is raised and nothing is stored as sent.
        provider.fail = true;
        assertThrows(Pipeline.PipelineException.class, () -> pipeline.handle(Fakes.event("c2", "security_advisory")));
        assertTrue(repository.saved.stream().noneMatch(e -> e.getId().equals("c2")));
    }

    /** Milestone 45f, H11: the move to the next address is part of the one inline delivery. */
    @Test
    void aCriticalEventPassesToTheNextWebhookAddressInlineAndIsPostedOneTime() throws Exception {
        AtomicInteger posts = new AtomicInteger();
        HttpServer receiver = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        receiver.createContext("/", exchange -> {
            posts.incrementAndGet();
            exchange.sendResponseHeaders(200, -1);
            exchange.close();
        });
        receiver.start();
        try {
            List<String> tried = new ArrayList<>();
            PinnedWebhookPoster.Connector firstRefuses = (address, timeout) -> {
                tried.add(address.getAddress().getHostAddress());
                if (tried.size() == 1) {
                    throw new ConnectException("refused");
                }
                Socket socket = new Socket();
                socket.connect(new InetSocketAddress("127.0.0.1", receiver.getAddress().getPort()), timeout);
                return socket;
            };
            PinnedWebhookPoster poster = new PinnedWebhookPoster(true, Duration.ofSeconds(5),
                    host -> new InetAddress[] {InetAddress.getByName("203.0.113.10"),
                            InetAddress.getByName("203.0.113.11")},
                    firstRefuses, (SSLSocketFactory) SSLSocketFactory.getDefault());
            Targets targets = new Targets(null, List.of("http://hooks.test/x"), null);
            var jobs = new MemoryStores.Deliveries();
            preferences.answer = new Adjustment("background", Status.DELAYED, "quiet hours");
            budget.allow = false;
            Pipeline pipeline = new Pipeline(Fakes.engine(), Providers.webhook(poster), repository)
                    .withClassifier(classifier)
                    .withPreferences(preferences)
                    .withBudget(budget)
                    .withOutbox(new QueueOutbox(jobs, targets, Map.of("standard", List.of("slack")), Clock.systemUTC()))
                    .withCriticalTargets(targets);

            Event result = pipeline.handle(Fakes.event("h1", "security_advisory"));

            assertEquals(1, posts.get(), "posted one time, before handle returns");
            assertEquals(List.of("203.0.113.10", "203.0.113.11"), tried);
            assertEquals(Status.SENT, result.getDecisionState().getStatus());
            assertEquals(1, jobs.list(10).size());
            assertTrue(jobs.list(10).stream().allMatch(Delivery.Job::direct), "only the log of the inline delivery");
        } finally {
            receiver.stop(0);
        }
    }

    @Test
    void anOverrideNeverTouchesACriticalEventAndFeedbackCannotMuteOne() {
        var overrides = new Overrides.Service(new com.agentpulse.notification.infrastructure.FeedbackStores.MemoryOverrides(), Clock.systemUTC());
        overrides.upsert(new Overrides.Override("", "github", "", "", "never", "sam", "", null));
        overrides.upsert(new Overrides.Override("", "github", "security_advisory", "", "never", "sam", "", null));
        preferences.answer = new Adjustment("background", Status.DELAYED, "quiet hours");
        budget.allow = false;
        Pipeline pipeline = armed().withOverrides(overrides);

        Event result = pipeline.handle(Fakes.event("c8", "security_advisory"));

        assertEquals("critical", result.getAttentionClass(), "a never override cannot demote a critical event");
        assertEquals("security vulnerability detected", result.getDecisionState().getReason(), "decided by its rule alone");
        assertEquals(Status.SENT, result.getDecisionState().getStatus());
        assertEquals(1, provider.sent.size(), "delivered inline");
        assertEquals(0, outbox.enqueued);

        // And the feedback path refuses to create such an override in the first place.
        var feedback = new Feedback.Service(new com.agentpulse.notification.infrastructure.FeedbackStores.MemoryFeedback(),
                id -> java.util.Optional.of(result), overrides, Clock.systemUTC());
        assertThrows(Feedback.InvalidException.class,
                () -> feedback.record("sam", new Feedback.Input(result.getId(), "never", "", ""), true));
    }

    @Test
    void aCriticalEventIsNeverClassifiedByTheRealHeuristicAndNeverAppearsInADigest() {
        Heuristic heuristic = new Heuristic();
        com.agentpulse.notification.infrastructure.InMemoryEventRepository real = new com.agentpulse.notification.infrastructure.InMemoryEventRepository(Clock.systemUTC());
        Pipeline pipeline = new Pipeline(Fakes.engine(), provider, real)
                .withClassifier(GuardedClassifier.of(heuristic)).withBudget(budget).withOutbox(outbox);
        budget.allow = false;

        Event critical = pipeline.handle(Fakes.event("c7", "security_advisory",
                new java.util.LinkedHashMap<>(java.util.Map.of("sender", java.util.Map.of("type", "Bot")))));

        assertEquals("critical", critical.getAttentionClass(), "a bot-sent, otherwise noisy advisory is still critical");
        assertEquals("", critical.getDecisionState().getModelVersion(), "the heuristic never judged it");
        assertEquals(0, budget.calls, "and it was never counted against the budget");
        assertEquals(Status.SENT, critical.getDecisionState().getStatus());
        assertThrows(IllegalArgumentException.class, () -> heuristic.classify(critical));

        // Even a stored critical event whose status says "digest" cannot be put in a digest.
        critical.getDecisionState().setStatus(Status.DIGEST);
        Digests.Generator generator = new Digests.Generator(() -> java.util.List.of(critical),
                new com.agentpulse.notification.infrastructure.DigestStores.Memory(), heuristic, heuristic, Clock.systemUTC());
        assertEquals(null, generator.generate("test"));
        assertTrue(heuristic.summarize(java.util.List.of(critical)).groups().isEmpty());
    }

    @Test
    void preferencesAndOverridesRefuseACriticalEventEvenIfCalledDirectly() {
        var overrides = new Overrides.Service(new com.agentpulse.notification.infrastructure.FeedbackStores.MemoryOverrides(), Clock.systemUTC());
        overrides.upsert(new Overrides.Override("", "github", "", "", "never", "sam", "", null));
        preferences.answer = new Adjustment("background", Status.DELAYED, "quiet hours");
        Pipeline pipeline = armed().withOverrides(overrides);
        Event critical = Fakes.event("c6", "security_advisory");
        critical.setAttentionClass("critical");
        critical.setDecisionState(new com.agentpulse.notification.domain.DecisionState("security", "advisory"));

        assertFalse(pipeline.applyPreferences(critical), "no override or preference decided a critical event");

        assertEquals("critical", critical.getAttentionClass());
        assertEquals("", critical.getDecisionState().getStatus(), "not delayed, not sent to the digest");
        assertEquals("security", critical.getDecisionState().getReason());
        assertEquals(0, preferences.calls, "quiet hours were never even consulted");
    }

    @Test
    void learningNeverLearnsFromCriticalEventsNorChangesACriticalOrLockedRule() {
        Clock clock = Clock.systemUTC();
        MemoryStores.Rules store = new MemoryStores.Rules();
        RulesService rules = new RulesService(store, new PolicyEngine(List.of()), List.of(
                new Rule("", "advisory", "", new Rule.Condition("github", "security_advisory", ""),
                        new Rule.Outcome("critical", "security", false), false, true),
                new Rule("", "default", "", new Rule.Condition("github", ""  , ""), new Rule.Outcome("standard", "r", false), false, false)));
        com.agentpulse.notification.infrastructure.FeedbackStores.MemoryFeedback fb = new com.agentpulse.notification.infrastructure.FeedbackStores.MemoryFeedback();
        com.agentpulse.notification.infrastructure.LearningStores.Memory repo = new com.agentpulse.notification.infrastructure.LearningStores.Memory();
        java.util.List<Event> events = new java.util.ArrayList<>();
        Learning.Service learning = new Learning.Service(repo, fb::list, () -> java.util.List.copyOf(events), Learning.ruleEditor(rules),
                o -> o, new Learning.Config(5, 2, null), clock);

        // Twenty people dismiss critical advisories. Nothing may be learned from that.
        for (int i = 0; i < 20; i++) {
            Event critical = new Event("c" + i, "github", "security_advisory", "acme/api", null);
            critical.setAttentionClass("critical");
            critical.setDecisionState(new com.agentpulse.notification.domain.DecisionState("security", "advisory"));
            events.add(critical);
            fb.add(new Feedback.Entry("f" + i, "c" + i, "sam", "dismissed", "", "", "", "github", "security_advisory", "acme/api", clock.instant()));
        }
        assertTrue(learning.review().isEmpty(), "feedback about critical events is never learned from");

        // A suggestion crafted against the locked critical rule is refused, and the rule is unchanged.
        Rule locked = rules.list().stream().filter(Rule::locked).findFirst().orElseThrow();
        repo.save(new Learning.Suggestion("crafted", "demote", "pending", "github", "security_advisory", "", locked.id(), locked.name(), "s", "p",
                new Learning.Evidence(20, 0, 0, 0, 0), clock.instant(), clock.instant(), "", null));
        assertThrows(Learning.GuardrailException.class, () -> learning.apply("crafted", "admin"));
        Rule after = rules.list().stream().filter(Rule::locked).findFirst().orElseThrow();
        assertEquals("critical", after.then().attentionClass());
        assertTrue(after.locked());
        assertEquals("pending", repo.get("crafted").status(), "refused, so it is still pending, not applied");
    }

    @Test
    void scoreTuningNeverLearnsFromCriticalEventsNorAdjustsACriticalOrLockedScope() {
        Clock clock = Clock.systemUTC();
        MemoryStores.Rules store = new MemoryStores.Rules();
        RulesService rules = new RulesService(store, new PolicyEngine(List.of()), List.of(
                new Rule("", "advisory", "", new Rule.Condition("github", "security_advisory", ""),
                        new Rule.Outcome("critical", "security", false), false, true),
                new Rule("", "default", "", new Rule.Condition("github", "", ""), new Rule.Outcome("standard", "r", true), false, false)));
        com.agentpulse.notification.infrastructure.FeedbackStores.MemoryFeedback fb = new com.agentpulse.notification.infrastructure.FeedbackStores.MemoryFeedback();
        com.agentpulse.notification.infrastructure.TuningStores.MemoryAdjustments adjustments = new com.agentpulse.notification.infrastructure.TuningStores.MemoryAdjustments();
        java.util.List<Event> events = new java.util.ArrayList<>();
        Tuning.Snapshot snapshot = new Tuning.Snapshot(java.time.Duration.ofHours(1), clock);
        Tuning.Tuner tuner = new Tuning.Tuner(adjustments, new com.agentpulse.notification.infrastructure.TuningStores.MemoryRuns(), fb::list,
                () -> java.util.List.copyOf(events), rules::list, snapshot, new Tuning.Config(5, 1, 20, null, null), clock);

        // Many people dismiss critical events. Nothing may be learned from that.
        for (int i = 0; i < 30; i++) {
            Event critical = new Event("c" + i, "github", "security_advisory", "acme/api", null);
            critical.setAttentionClass("critical");
            com.agentpulse.notification.domain.DecisionState state = new com.agentpulse.notification.domain.DecisionState("security", "advisory");
            state.setStatus("sent");
            critical.setDecisionState(state);
            events.add(critical);
            fb.add(new Feedback.Entry("f" + i, "c" + i, i % 2 == 0 ? "sam" : "alex", "dismissed", "", "", "", "github", "security_advisory", "acme/api", clock.instant()));
        }
        assertEquals(0, tuner.runNow().proposalsMade(), "feedback about critical events is never learned from");
        assertTrue(tuner.list("").isEmpty());

        // A proposal crafted against the locked critical rule's scope is refused, stays proposed, and nothing becomes active.
        adjustments.save(new Tuning.Adjustment("crafted", "github", "security_advisory", "", -20, "proposed", Tuning.Evidence.NONE,
                new Tuning.Impact(0, 0), 0, clock.instant(), clock.instant(), "", null));
        assertThrows(Tuning.GuardrailException.class, () -> tuner.approve("crafted", "admin"));
        assertEquals("proposed", adjustments.get("crafted").status());
        assertEquals(0, snapshot.size());

        // Even an active row for that scope is left out of the snapshot, and the heuristic refuses a critical event outright.
        adjustments.save(new Tuning.Adjustment("sneaky", "github", "security_advisory", "", -20, "active", Tuning.Evidence.NONE,
                new Tuning.Impact(0, 0), 1, clock.instant(), clock.instant(), "", null));
        tuner.refreshSnapshot();
        assertEquals(0, snapshot.size(), "a scope a critical or locked rule covers is never applied");
        snapshot.set(1, java.util.List.of(new Tuning.Applied("sneaky", "github", "security_advisory", "", -20, "s")));
        Event critical = new Event("x", "github", "security_advisory", "", null);
        critical.setAttentionClass("critical");
        assertThrows(IllegalArgumentException.class, () -> new Heuristic().withTuning(snapshot).classify(critical));
        assertThrows(IllegalArgumentException.class, () -> GuardedClassifier.of(new Heuristic().withTuning(snapshot)).classify(critical));
    }

    @Test
    void aCriticalRuleCanNeverNarrowWhereACriticalEventGoes() {
        // Even a stored rule that wrongly carries a channel override cannot narrow a critical event.
        Rule bad = new Rule("1", "bad", "", new Rule.Condition("github", "security_advisory", ""),
                new Rule.Outcome("critical", "security", false, List.of("slack")), false, true);
        preferences.answer = new Adjustment("background", Status.DELAYED, "quiet hours");
        budget.allow = false;
        Pipeline pipeline = new Pipeline(new PolicyEngine(List.of(bad)), provider, repository)
                .withClassifier(classifier).withPreferences(preferences).withBudget(budget).withOutbox(outbox);

        Event result = pipeline.handle(Fakes.event("c9", "security_advisory"));

        assertTrue(result.getRouteChannels().isEmpty(), "no override survives on a critical event");
        assertEquals(0, outbox.enqueued);
        assertEquals(1, provider.sent.size(), "delivered inline to every configured channel");
        assertEquals(Status.SENT, result.getDecisionState().getStatus());
    }

    // ---- Milestone 35: the queue, Redis dedup and /notify ----------------------------------------------------------

    /** A Redis stand-in shared by "replicas", with a switch to take it down. */
    private static final class SharedRedis implements com.agentpulse.notification.infrastructure.RedisDeduper.KeyStore {
        final java.util.Map<String, String> data = new java.util.HashMap<>();
        boolean down;

        @Override public boolean setIfAbsent(String key, String value, Duration ttl) {
            check();
            return data.putIfAbsent(key, value) == null;
        }
        @Override public java.util.Optional<String> get(String key) {
            check();
            return java.util.Optional.ofNullable(data.get(key));
        }
        @Override public void deleteIfEquals(String key, String value) {
            check();
            data.remove(key, value);
        }
        private void check() {
            if (down) {
                throw new IllegalStateException("connection refused");
            }
        }
    }

    private Pipeline withRealQueueAndRedis(SharedRedis redis, com.agentpulse.notification.infrastructure.MemoryStores.Deliveries jobs) {
        Targets targets = new Targets(null, List.of("https://hooks.slack.com/services/x"), null);
        return new Pipeline(Fakes.engine(), provider, repository)
                .withDeduper(new com.agentpulse.notification.infrastructure.RedisDeduper(redis, Duration.ofMinutes(10)))
                .withClassifier(classifier)
                .withBudget(budget)
                .withOutbox(new QueueOutbox(jobs, targets, java.util.Map.of("standard", List.of("slack")), Clock.systemUTC()))
                .withCriticalTargets(targets);
    }

    @Test
    void criticalEventsAreNeverMergedByRedisDedupAndNeverEnterTheDurableQueue() {
        SharedRedis redis = new SharedRedis();
        var jobs = new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries();
        Pipeline pipeline = withRealQueueAndRedis(redis, jobs);

        Event first = pipeline.handle(Fakes.event("c1", "security_advisory"));
        Event repeat = pipeline.handle(Fakes.event("c2", "security_advisory"));

        assertEquals(Status.SENT, first.getDecisionState().getStatus());
        assertEquals(Status.SENT, repeat.getDecisionState().getStatus(), "Redis says duplicate; a critical event ignores it");
        assertEquals("", repeat.getMergedInto());
        assertEquals(2, provider.sent.size());
        assertEquals(1, redis.data.size(), "Redis did record the key, as in the Go service");
        assertTrue(jobs.list(10).stream().allMatch(com.agentpulse.notification.application.Delivery.Job::direct),
                "the queue holds only the log of the inline deliveries");
        assertEquals(0, jobs.claim(java.time.Instant.now().plusSeconds(60), Duration.ofMinutes(1), 10).size(),
                "nothing the worker could ever send");
        assertEquals(0, classifier.calls);
        assertEquals(0, budget.calls);
    }

    @Test
    void aStandardEventIsStillQueuedAndMergedThroughTheSameRealParts() {
        classifier.answer = "standard";
        SharedRedis redis = new SharedRedis();
        var jobs = new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries();
        Pipeline pipeline = withRealQueueAndRedis(redis, jobs);

        pipeline.handle(Fakes.pullRequest("e1", 1));
        Event repeat = pipeline.handle(Fakes.pullRequest("e2", 1));

        assertEquals(Status.MERGED, repeat.getDecisionState().getStatus());
        assertEquals(1, jobs.list(10).size(), "queued once; the merged repeat adds nothing");
    }

    @Test
    void whenRedisIsDownEventsFailOpenAndACriticalEventIsStillDeliveredAndThreaded() {
        SharedRedis redis = new SharedRedis();
        redis.down = true;
        var jobs = new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries();
        Pipeline pipeline = withRealQueueAndRedis(redis, jobs);

        Event critical = pipeline.handle(Fakes.event("c1", "security_advisory"));
        assertEquals(Status.SENT, critical.getDecisionState().getStatus());
        assertFalse(critical.getThreadId().isEmpty(), "still threaded without Redis");
        assertFalse(critical.getDedupKey().isEmpty());

        classifier.answer = "standard";
        Event standard = pipeline.handle(Fakes.pullRequest("e1", 1));
        assertEquals(Status.QUEUED, standard.getDecisionState().getStatus(), "treated as unique, not lost");
    }

    @Test
    void aCriticalNotificationSentThroughNotifyIsDeliveredInlineAndTouchesNoQueueDedupOrAi() {
        var jobs = new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries();
        Notify.Service service = new Notify.Service(new Notify.Limits(List.of("hooks.slack.com"), List.of()), provider);

        service.send(new Notify.Request(new Notify.Agent("pager-bot", "", "ops"), "[CRITICAL] database down", "all writes fail",
                List.of("oncall@example.com"), List.of("https://hooks.slack.com/services/x"), null, null));

        assertEquals(1, provider.sent.size(), "delivered synchronously, before send() returned");
        assertEquals(List.of("oncall@example.com"), provider.sent.get(0).targets().email());
        assertTrue(jobs.list(10).isEmpty(), "never in the durable queue");
        assertEquals(0, classifier.calls);
        assertEquals(0, budget.calls);
        assertEquals(0, preferences.calls);
        assertEquals(List.of("deliver"), order, "nothing was stored or deferred; the provider was the only step");
    }

    // ---- email through Novu ------------------------------------------------------------------------------------

    private static final Targets NOVU_TARGETS = new Targets(List.of("oncall@example.com"),
            List.of("https://hooks.slack.com/services/x"), null);

    /** A fake Novu that waits for {@code release}, then answers {@code status}. */
    private static com.sun.net.httpserver.HttpServer fakeNovu(int status, java.util.concurrent.CountDownLatch release,
                                                             List<String> triggers) throws java.io.IOException {
        com.sun.net.httpserver.HttpServer novu = com.sun.net.httpserver.HttpServer.create(
                new java.net.InetSocketAddress("127.0.0.1", 0), 0);
        novu.createContext("/", x -> {
            triggers.add(new String(x.getRequestBody().readAllBytes(), java.nio.charset.StandardCharsets.UTF_8));
            try {
                release.await(5, java.util.concurrent.TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            // Novu counts a trigger only when the reply says that it is processed.
            byte[] reply = status / 100 == 2
                    ? "{\"data\":{\"acknowledged\":true,\"status\":\"processed\"}}"
                            .getBytes(java.nio.charset.StandardCharsets.UTF_8)
                    : new byte[0];
            x.sendResponseHeaders(status, reply.length == 0 ? -1 : reply.length);
            x.getResponseBody().write(reply);
            x.close();
        });
        novu.start();
        return novu;
    }

    private Pipeline withNovu(com.sun.net.httpserver.HttpServer novu, NotificationProvider smtp,
                              NotificationProvider slack, com.agentpulse.notification.infrastructure.MemoryStores.Deliveries jobs) {
        NotificationProvider email = com.agentpulse.notification.infrastructure.Providers.fallback(
                com.agentpulse.notification.infrastructure.Providers.novu(
                        "http://127.0.0.1:" + novu.getAddress().getPort(), "test-key", "wf"), smtp);
        return new Pipeline(Fakes.engine(), com.agentpulse.notification.infrastructure.Providers.all(List.of(slack, email)),
                new Fakes.RecordingRepository(new ArrayList<>()))
                .withOutbox(new QueueOutbox(jobs, NOVU_TARGETS, Map.of("standard", List.of("email")), Clock.systemUTC()))
                .withCriticalTargets(NOVU_TARGETS);
    }

    @Test
    void aCriticalEmailGoesThroughNovuInlineAndTheFallbackStaysIdle() throws Exception {
        List<String> triggers = java.util.Collections.synchronizedList(new ArrayList<>());
        var novu = fakeNovu(201, new java.util.concurrent.CountDownLatch(0), triggers);
        var smtp = new Fakes.RecordingProvider(new ArrayList<>());
        var slack = new Fakes.RecordingProvider(new ArrayList<>());
        var jobs = new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries();
        try {
            Event result = withNovu(novu, smtp, slack, jobs).handle(Fakes.event("c1", "security_advisory"));

            assertEquals(Status.SENT, result.getDecisionState().getStatus());
            assertEquals(1, triggers.size(), "triggered before handle() returned");
            assertTrue(triggers.get(0).contains("oncall@example.com"));
            assertTrue(smtp.sent.isEmpty(), "nobody is emailed twice");
            assertEquals(1, slack.sent.size());
            assertTrue(jobs.list(10).stream().allMatch(com.agentpulse.notification.application.Delivery.Job::direct),
                    "never queued");
        } finally {
            novu.stop(0);
        }
    }

    @Test
    void whenNovuRefusesACriticalEmailSmtpSendsIt() throws Exception {
        var novu = fakeNovu(401, new java.util.concurrent.CountDownLatch(0), new ArrayList<>());
        var smtp = new Fakes.RecordingProvider(new ArrayList<>());
        try {
            Event result = withNovu(novu, smtp, new Fakes.RecordingProvider(new ArrayList<>()),
                    new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries())
                    .handle(Fakes.event("c1", "security_advisory"));

            assertEquals(Status.SENT, result.getDecisionState().getStatus());
            assertEquals(1, smtp.sent.size());
            assertEquals(List.of("oncall@example.com"), smtp.sent.get(0).targets().email());
        } finally {
            novu.stop(0);
        }
    }

    @Test
    void whenNovuAndSmtpBothFailTheCriticalDeliveryFailsLoudlyAndIsRecordedDead() throws Exception {
        var novu = fakeNovu(503, new java.util.concurrent.CountDownLatch(0), new ArrayList<>());
        var smtp = new Fakes.RecordingProvider(new ArrayList<>());
        smtp.fail = true;
        var slack = new Fakes.RecordingProvider(new ArrayList<>());
        var jobs = new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries();
        try {
            Pipeline pipeline = withNovu(novu, smtp, slack, jobs);
            assertThrows(Pipeline.PipelineException.class,
                    () -> pipeline.handle(Fakes.event("c1", "security_advisory")));
            assertEquals(1, slack.sent.size(), "one failing channel never stops another");
            assertTrue(jobs.list(10).stream().anyMatch(j -> j.direct() && j.status().equals("dead")));
        } finally {
            novu.stop(0);
        }
    }

    @Test
    void aHangingNovuDoesNotDelayTheCriticalSlackAlert() throws Exception {
        var release = new java.util.concurrent.CountDownLatch(1);
        var slackDone = new java.util.concurrent.CountDownLatch(1);
        var novu = fakeNovu(201, release, new ArrayList<>());
        NotificationProvider slack = new NotificationProvider() {
            @Override public void send(com.agentpulse.notification.application.Ports.Notification n) { slackDone.countDown(); }
            @Override public String name() { return "webhook"; }
        };
        try {
            Pipeline pipeline = withNovu(novu, new Fakes.RecordingProvider(new ArrayList<>()), slack,
                    new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries());
            Thread sender = new Thread(() -> pipeline.handle(Fakes.event("c1", "security_advisory")));
            sender.start();
            assertTrue(slackDone.await(2, java.util.concurrent.TimeUnit.SECONDS), "slack was sent while Novu hung");
            assertTrue(sender.isAlive(), "the delivery still waits for Novu");
            release.countDown();
            sender.join(5000);
            assertFalse(sender.isAlive());
        } finally {
            release.countDown();
            novu.stop(0);
        }
    }

    @Test
    void aHangingNovuDoesNotDelayALaterCriticalSlackAlert() throws Exception {
        var release = new java.util.concurrent.CountDownLatch(1);
        var firstTwo = new java.util.concurrent.CountDownLatch(2);
        var allThree = new java.util.concurrent.CountDownLatch(3);
        var novu = fakeNovu(201, release, java.util.Collections.synchronizedList(new ArrayList<>()));
        NotificationProvider slack = new NotificationProvider() {
            @Override public void send(com.agentpulse.notification.application.Ports.Notification n) {
                firstTwo.countDown();
                allThree.countDown();
            }
            @Override public String name() { return "webhook"; }
        };
        List<Thread> senders = new ArrayList<>();
        try {
            Pipeline pipeline = withNovu(novu, new Fakes.RecordingProvider(new ArrayList<>()), slack,
                    new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries());
            for (String id : List.of("c1", "c2", "c3")) {
                if (id.equals("c3")) {
                    assertTrue(firstTwo.await(2, java.util.concurrent.TimeUnit.SECONDS), "the first two are in flight");
                }
                Thread sender = new Thread(() -> pipeline.handle(Fakes.event(id, "security_advisory")));
                senders.add(sender);
                sender.start();
            }
            assertTrue(allThree.await(2, java.util.concurrent.TimeUnit.SECONDS),
                    "the third critical Slack alert must not queue behind sends waiting for Novu");
        } finally {
            release.countDown();
            for (Thread sender : senders) {
                sender.join(10000);
            }
            novu.stop(0);
        }
    }

    // ---- text messages through Amazon SNS -----------------------------------------------------------------------

    /** A critical event is texted inline through SNS, and an SNS failure fails its delivery loudly. */
    @Test
    void aCriticalEventIsTextedInlineThroughSnsAndAnSnsFailureFailsItLoudly() throws Exception {
        var status = new java.util.concurrent.atomic.AtomicInteger(200);
        List<String> bodies = java.util.Collections.synchronizedList(new ArrayList<>());
        var sns = com.sun.net.httpserver.HttpServer.create(new java.net.InetSocketAddress("127.0.0.1", 0), 0);
        sns.createContext("/", x -> {
            bodies.add(new String(x.getRequestBody().readAllBytes(), java.nio.charset.StandardCharsets.UTF_8));
            x.sendResponseHeaders(status.get(), -1);
            x.close();
        });
        sns.start();
        try {
            var gateway = new com.agentpulse.notification.infrastructure.SmsGateways.Sns(
                    new com.agentpulse.notification.infrastructure.Config.Aws("eu-west-1", "AKIDEXAMPLE", "secret", ""),
                    Clock.systemUTC(), null, java.net.URI.create("http://127.0.0.1:" + sns.getAddress().getPort() + "/"));
            Targets targets = new Targets(null, null, null, List.of("+14155550100"));
            var jobs = new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries();
            try (var all = com.agentpulse.notification.infrastructure.Providers.all(
                    List.of(com.agentpulse.notification.infrastructure.Providers.sms(gateway)))) {
                Pipeline pipeline = new Pipeline(Fakes.engine(), all, repository)
                        .withDeduper(new MemoryDeduper(Duration.ofMinutes(10), Clock.systemUTC()))
                        .withClassifier(classifier).withPreferences(preferences).withBudget(budget)
                        .withOutbox(new QueueOutbox(jobs, targets, Map.of("standard", List.of("sms")), Clock.systemUTC()))
                        .withCriticalTargets(targets);

                Event sent = pipeline.handle(Fakes.event("c1", "security_advisory"));
                assertEquals(Status.SENT, sent.getDecisionState().getStatus());
                assertEquals(1, bodies.size(), "texted inline, before handle returned");
                assertTrue(bodies.get(0).contains("PhoneNumber=%2B14155550100"), bodies.get(0));

                status.set(500);
                Pipeline.PipelineException e = assertThrows(Pipeline.PipelineException.class,
                        () -> pipeline.handle(Fakes.event("c2", "security_advisory")));
                assertTrue(String.valueOf(e.getCause()).contains("sns gateway returned status 500")
                        || e.getMessage().contains("sns gateway returned status 500"), e.toString());
                assertEquals(2, bodies.size(), "tried inline, not queued for later");
                assertTrue(jobs.list(10).stream().anyMatch(j -> j.direct() && j.status().equals("dead")),
                        "the failure is recorded as a dead direct delivery");
                assertTrue(jobs.list(10).stream().allMatch(Delivery.Job::direct), "nothing for the worker");
                assertEquals(0, classifier.calls);
                assertEquals(0, budget.calls);
                assertEquals(0, preferences.calls);
            }
        } finally {
            sns.stop(0);
        }
    }

    // ---- Slack through the pinned webhook poster -----------------------------------------------------------------

    /**
     * A critical event reaches an allowed webhook inline, at the address that was checked. A host that resolves to a
     * blocked address fails the delivery loudly, so the sender retries.
     */
    @Test
    void aCriticalEventIsPostedInlineToTheCheckedAddressAndABlockedAddressFailsItLoudly() throws Exception {
        var release = new java.util.concurrent.atomic.AtomicReference<>("203.0.113.10");
        List<String> posted = java.util.Collections.synchronizedList(new ArrayList<>());
        List<String> dialled = java.util.Collections.synchronizedList(new ArrayList<>());
        var slack = com.sun.net.httpserver.HttpServer.create(new java.net.InetSocketAddress("127.0.0.1", 0), 0);
        slack.createContext("/", x -> {
            posted.add(new String(x.getRequestBody().readAllBytes(), java.nio.charset.StandardCharsets.UTF_8));
            x.sendResponseHeaders(200, -1);
            x.close();
        });
        slack.start();
        var poster = new com.agentpulse.notification.infrastructure.PinnedWebhookPoster(true, Duration.ofSeconds(5),
                host -> new java.net.InetAddress[] {java.net.InetAddress.getByName(release.get())},
                (address, timeout) -> {
                    dialled.add(address.getAddress().getHostAddress());
                    return new java.net.Socket("127.0.0.1", slack.getAddress().getPort());
                },
                (javax.net.ssl.SSLSocketFactory) javax.net.ssl.SSLSocketFactory.getDefault());
        Targets targets = new Targets(null, List.of("http://hooks.test/services/x"), null);
        var jobs = new com.agentpulse.notification.infrastructure.MemoryStores.Deliveries();
        try (var all = com.agentpulse.notification.infrastructure.Providers.all(
                List.of(com.agentpulse.notification.infrastructure.Providers.webhook(poster)))) {
            Pipeline pipeline = new Pipeline(Fakes.engine(), all, repository)
                    .withDeduper(new MemoryDeduper(Duration.ofMinutes(10), Clock.systemUTC()))
                    .withClassifier(classifier).withPreferences(preferences).withBudget(budget)
                    .withOutbox(new QueueOutbox(jobs, targets, Map.of("standard", List.of("webhook")), Clock.systemUTC()))
                    .withCriticalTargets(targets);

            Event sent = pipeline.handle(Fakes.event("c1", "security_advisory"));
            assertEquals(Status.SENT, sent.getDecisionState().getStatus());
            assertEquals(1, posted.size(), "posted inline, before handle returned");
            assertEquals(List.of("203.0.113.10"), dialled);

            release.set("127.0.0.1");
            assertThrows(Pipeline.PipelineException.class,
                    () -> pipeline.handle(Fakes.event("c2", "security_advisory")));
            assertEquals(1, posted.size(), "a blocked address is never posted to");
            assertEquals(1, dialled.size(), "and never connected to");
            assertTrue(jobs.list(10).stream().anyMatch(j -> j.direct() && j.status().equals("dead")),
                    "the failure is recorded as a dead direct delivery");
            assertTrue(jobs.list(10).stream().allMatch(Delivery.Job::direct), "nothing for the worker");
            assertEquals(0, classifier.calls);
            assertEquals(0, budget.calls);
            assertEquals(0, preferences.calls);
        } finally {
            slack.stop(0);
        }
    }

    @Test
    void aFailedCriticalWebhookPostIsNotSavedAndTheRetrySends() throws Exception {
        var status = new java.util.concurrent.atomic.AtomicInteger(500);
        var posts = new java.util.concurrent.atomic.AtomicInteger();
        var slack = com.sun.net.httpserver.HttpServer.create(new java.net.InetSocketAddress("127.0.0.1", 0), 0);
        slack.createContext("/", x -> {
            x.getRequestBody().readAllBytes();
            posts.incrementAndGet();
            x.sendResponseHeaders(status.get(), -1);
            x.close();
        });
        slack.start();
        Targets targets = new Targets(null,
                List.of("http://127.0.0.1:" + slack.getAddress().getPort() + "/services/x"), null);
        try (var all = com.agentpulse.notification.infrastructure.Providers.all(
                List.of(com.agentpulse.notification.infrastructure.Providers.webhook(false)))) {
            Pipeline pipeline = new Pipeline(Fakes.engine(), all, repository)
                    .withDeduper(new MemoryDeduper(Duration.ofMinutes(10), Clock.systemUTC()))
                    .withCriticalTargets(targets);

            assertThrows(Pipeline.PipelineException.class,
                    () -> pipeline.handle(Fakes.event("c1", "security_advisory")));
            assertTrue(repository.saved.isEmpty(), "not stored, so the retry is not a duplicate");

            status.set(200);
            Event sent = pipeline.handle(Fakes.event("c1", "security_advisory"));
            assertEquals(Status.SENT, sent.getDecisionState().getStatus());
            assertEquals(2, posts.get());
            assertEquals(1, repository.saved.size());
        } finally {
            slack.stop(0);
        }
    }
}
