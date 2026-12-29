package com.agentpulse.notification.infrastructure;

import ch.qos.logback.classic.Level;
import ch.qos.logback.classic.Logger;
import ch.qos.logback.classic.spi.ILoggingEvent;
import ch.qos.logback.core.read.ListAppender;
import com.agentpulse.notification.Main;
import com.agentpulse.notification.application.Delivery;
import com.agentpulse.notification.application.Dispatcher;
import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Targets;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.domain.Rule;
import com.agentpulse.notification.domain.Status;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.slf4j.LoggerFactory;

import java.io.IOException;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The Novu provider, the fallback and their settings, against the fixture shared with the Go service. */
class NovuProviderTest {
    private static final ObjectMapper JSON = new ObjectMapper();
    private final List<HttpServer> servers = new ArrayList<>();
    private final CountDownLatch release = new CountDownLatch(1);

    private static final String PROCESSED = "{\"data\":{\"acknowledged\":true,\"status\":\"processed\"}}";

    private record Seen(String method, String path, String auth, String contentType, String body) {}

    @AfterEach
    void stopServers() {
        release.countDown();
        servers.forEach(s -> s.stop(0));
    }

    private static JsonNode fixture() throws IOException {
        return JSON.readTree(Files.readString(Path.of("../../docs/contract/providers/novu-trigger.json")));
    }

    private static Notification input(JsonNode f, int recipients) {
        JsonNode in = f.get("input");
        List<String> to = new ArrayList<>();
        in.get("recipients").forEach(r -> to.add(r.asText()));
        return new Notification(in.get("title").asText(), in.get("message").asText(), in.at("/agent/name").asText(),
                in.at("/agent/owner").asText(), in.at("/agent/group").asText(),
                new Targets(to.subList(0, recipients), null, null));
    }

    /** A fake Novu that answers the given statuses in turn (the last one repeats) and records each request. */
    private String server(List<Seen> seen, int... statuses) throws IOException {
        HttpServer s = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        s.createContext("/", ex -> {
            seen.add(new Seen(ex.getRequestMethod(), ex.getRequestURI().getPath(),
                    ex.getRequestHeaders().getFirst("Authorization"), ex.getRequestHeaders().getFirst("Content-Type"),
                    new String(ex.getRequestBody().readAllBytes(), StandardCharsets.UTF_8)));
            ex.getResponseHeaders().add("Location", "/elsewhere");
            int status = statuses[Math.min(seen.size(), statuses.length) - 1];
            reply(ex, status, status / 100 == 2 ? PROCESSED : "");
        });
        return start(s);
    }

    private static void reply(HttpExchange ex, int status, String body) throws IOException {
        byte[] bytes = body.getBytes(StandardCharsets.UTF_8);
        ex.sendResponseHeaders(status, bytes.length == 0 ? -1 : bytes.length);
        if (bytes.length > 0) {
            ex.getResponseBody().write(bytes);
        }
        ex.close();
    }

    /** A fake Novu that answers 201 with the given body. */
    private String replying(String body) throws IOException {
        HttpServer s = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        s.createContext("/", ex -> {
            ex.getRequestBody().readAllBytes();
            reply(ex, 201, body);
        });
        return start(s);
    }

    private String start(HttpServer s) {
        s.setExecutor(Executors.newCachedThreadPool(r -> {
            Thread t = new Thread(r);
            t.setDaemon(true);
            return t;
        }));
        s.start();
        servers.add(s);
        return "http://127.0.0.1:" + s.getAddress().getPort();
    }

    private static NotificationProvider provider(JsonNode f, String url) {
        return Providers.novu(url, f.get("apiKey").asText(), f.get("workflow").asText());
    }

    private static String result(Runnable send) {
        try {
            send.run();
            return "ok";
        } catch (Delivery.PermanentException e) {
            return "permanent";
        } catch (PortException e) {
            return "retry";
        }
    }

    private static void assertOutcome(JsonNode want, Runnable send, String label) {
        String message = "";
        try {
            send.run();
        } catch (RuntimeException e) {
            message = e.getMessage();
        }
        assertEquals(want.get("message").asText(), message, label);
        assertEquals(want.get("result").asText(), result(send), label);
    }

    @Test
    void theRequestsMatchTheSharedFixtureOnePerRecipientInOrder() throws Exception {
        JsonNode f = fixture();
        List<Seen> seen = new ArrayList<>();
        provider(f, server(seen, 201) + "/").send(input(f, 2));

        JsonNode want = f.get("request");
        assertEquals(want.get("bodies").size(), seen.size());
        for (int i = 0; i < seen.size(); i++) {
            Seen s = seen.get(i);
            assertEquals(want.get("method").asText(), s.method());
            assertEquals(want.get("path").asText(), s.path());
            assertEquals(want.at("/headers/Authorization").asText(), s.auth());
            assertEquals(want.at("/headers/Content-Type").asText(), s.contentType());
            assertEquals(want.get("bodies").get(i), JSON.readTree(s.body()));
        }
    }

    @Test
    void everyReplyStatusHasTheFixturesOutcomeAndRedirectsAreNotFollowed() throws Exception {
        JsonNode f = fixture();
        for (JsonNode c : f.get("outcomes")) {
            List<Seen> seen = new ArrayList<>();
            NotificationProvider novu = provider(f, server(seen, c.get("status").asInt()));
            assertOutcome(c, () -> novu.send(input(f, 1)), c.get("status").asText());
            // assertOutcome sends twice; a followed redirect would add requests to another path.
            assertEquals(2, seen.size(), c.toString());
            assertTrue(seen.stream().allMatch(s -> s.path().equals("/v1/events/trigger")), c.toString());
        }
    }

    @Test
    void aNetworkFailureCanBeRetried() throws Exception {
        JsonNode f = fixture();
        String url = server(new ArrayList<>(), 201);
        servers.get(0).stop(0);
        assertOutcome(f.get("networkError"), () -> provider(f, url).send(input(f, 1)), "network");
    }

    @Test
    void everyRecipientIsTriedAndTheSendIsPermanentOnlyIfEveryFailureIs() throws Exception {
        JsonNode f = fixture();
        for (JsonNode c : f.get("multiRecipient")) {
            int[] statuses = {c.get("statuses").get(0).asInt(), c.get("statuses").get(1).asInt()};
            List<Seen> seen = new ArrayList<>();
            NotificationProvider novu = provider(f, server(seen, statuses));
            assertEquals(c.get("result").asText(), result(() -> novu.send(input(f, 2))), c.get("name").asText());
            assertEquals(2, seen.size(), c.get("name").asText());
        }
        NotificationProvider both = provider(f, server(new ArrayList<>(), 400, 422));
        var e = assertThrows(Delivery.PermanentException.class, () -> both.send(input(f, 2)));
        assertEquals("novu refused the trigger (status 400)\nnovu refused the trigger (status 422)", e.getMessage());
    }

    @Test
    void theFallbackIsUsedOnlyWhenThePrimaryFailsWithTheFixturesOutcomes() throws Exception {
        JsonNode f = fixture();
        for (JsonNode c : f.get("fallback")) {
            List<String> calls = new ArrayList<>();
            NotificationProvider both = Providers.fallback(stub("novu", c.get("primary").asText(), calls),
                    stub("email", c.get("fallback").asText(), calls));
            String name = c.get("name").asText();
            String message = "";
            try {
                both.send(input(f, 1));
            } catch (RuntimeException e) {
                message = e.getMessage();
            }
            assertEquals(c.get("fallbackCalled").asBoolean() ? List.of("novu", "email") : List.of("novu"), calls, name);
            assertEquals(c.get("result").asText().equals("ok") ? "" : "novu failed\nemail failed", message, name);
            assertEquals(c.get("result").asText(), result(() -> both.send(input(f, 1))), name);
            assertEquals("novu>email", both.name());
        }
    }

    private static NotificationProvider stub(String name, String result, List<String> calls) {
        return new NotificationProvider() {
            @Override public void send(Notification n) {
                calls.add(name);
                if (result.equals("retry")) {
                    throw new PortException(name + " failed", null);
                }
                if (result.equals("permanent")) {
                    throw new Delivery.PermanentException(name + " failed");
                }
            }
            @Override public String name() { return name; }
        };
    }

    @Test
    void anInterruptedSendDoesNotStartTheFallback() {
        List<String> calls = new ArrayList<>();
        NotificationProvider both = Providers.fallback(stub("novu", "retry", calls), stub("email", "ok", calls));
        Thread.currentThread().interrupt();
        try {
            assertThrows(PortException.class, () -> both.send(new Notification("t", "m", "a", "", "g", Targets.none())));
            assertEquals(List.of("novu"), calls);
        } finally {
            assertTrue(Thread.interrupted());
        }
    }

    @Test
    void noRecipientsMeansNoRequestAndMissingTextIsSentEmpty() throws Exception {
        List<Seen> seen = new ArrayList<>();
        NotificationProvider novu = Providers.novu(server(seen, 201), "k", "w");
        novu.send(new Notification("t", "m", "a", "", "g", Targets.none()));
        assertTrue(seen.isEmpty());
        assertEquals("novu", novu.name());

        novu.send(new Notification("t", null, null, null, null, new Targets(List.of("a@example.com"), null, null)));
        assertEquals("", JSON.readTree(seen.get(0).body()).at("/payload/message").asText("missing"));
    }

    private static Notification one() {
        return new Notification("t", "m", "a", "", "g", new Targets(List.of("a@example.com"), null, null));
    }

    @Test
    void aHangingNovuTimesOutAndCanBeRetried() throws Exception {
        HttpServer s = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        s.createContext("/", ex -> {
            await();
            ex.close();
        });
        NotificationProvider novu = Providers.novu(start(s), "k", "w", Duration.ofMillis(300));
        long begin = System.nanoTime();
        var e = assertThrows(PortException.class, () -> novu.send(one()));
        assertEquals("novu could not be reached", e.getMessage());
        assertTrue(Duration.ofNanos(System.nanoTime() - begin).compareTo(Duration.ofSeconds(5)) < 0);
    }

    @Test
    void theReplyBodyIsLimitedInSizeAndTimeAndARefusalStatusDecidesAlone() throws Exception {
        HttpServer stalled = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        stalled.createContext("/", ex -> {
            ex.sendResponseHeaders(400, 0);
            ex.getResponseBody().flush();
            await();
            ex.close();
        });
        NotificationProvider refused = Providers.novu(start(stalled), "k", "w", Duration.ofMillis(500));
        assertThrows(Delivery.PermanentException.class, () -> refused.send(one()));

        HttpServer huge = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        huge.createContext("/", ex -> {
            ex.getRequestBody().readAllBytes();
            ex.sendResponseHeaders(201, 0);
            try (OutputStream out = ex.getResponseBody()) {
                byte[] chunk = new byte[64 * 1024];
                while (release.getCount() > 0) {
                    out.write(chunk);
                }
            } catch (IOException expected) {
                // the provider stops reading after 64 KiB and drops the connection
            }
        });
        NotificationProvider endless = Providers.novu(start(huge), "k", "w", Duration.ofSeconds(5));
        long begin = System.nanoTime();
        var cut = assertThrows(PortException.class, () -> endless.send(one()));
        assertEquals("novu did not process the trigger (status unknown)", cut.getMessage());
        assertTrue(Duration.ofNanos(System.nanoTime() - begin).compareTo(Duration.ofSeconds(4)) < 0,
                "an endless reply is dropped, not read until the timeout");
    }

    @Test
    void everyReplyBodyHasTheFixturesOutcome() throws Exception {
        JsonNode f = fixture();
        assertFalse(f.get("replies").isEmpty());
        for (JsonNode c : f.get("replies")) {
            NotificationProvider novu = provider(f, replying(c.get("body").asText()));
            assertOutcome(c, () -> novu.send(input(f, 1)), c.get("name").asText());
        }
    }

    @Test
    void aStalledAcceptedReplyFailsAfterTheTimeout() throws Exception {
        HttpServer stalled = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        stalled.createContext("/", ex -> {
            ex.sendResponseHeaders(201, 0);
            ex.getResponseBody().flush();
            await();
            ex.close();
        });
        NotificationProvider novu = Providers.novu(start(stalled), "k", "w", Duration.ofMillis(500));
        var e = assertThrows(PortException.class, () -> novu.send(one()));
        assertEquals("novu did not process the trigger (status unknown)", e.getMessage());
    }

    private void await() {
        try {
            release.await(10, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    @Test
    void neitherTheKeyNorARecipientReachesAnErrorOrALog() throws Exception {
        JsonNode f = fixture();
        String key = f.get("apiKey").asText();
        Logger root = (Logger) LoggerFactory.getLogger(org.slf4j.Logger.ROOT_LOGGER_NAME);
        Level before = root.getLevel();
        ListAppender<ILoggingEvent> logs = new ListAppender<>();
        logs.start();
        root.addAppender(logs);
        root.setLevel(Level.DEBUG);
        List<String> errors = new ArrayList<>();
        try {
            for (NotificationProvider novu : List.of(provider(f, server(new ArrayList<>(), 401)),
                    provider(f, server(new ArrayList<>(), 503)), provider(f, "http://127.0.0.1:1"),
                    // A key no header can carry: the JDK quotes the value it refuses.
                    Providers.novu("http://127.0.0.1:1", key + "\n" + key, "w"))) {
                try (var all = Providers.all(List.of(Providers.fallback(novu, stub("email", "retry", new ArrayList<>()))))) {
                    all.send(input(f, 2));
                } catch (RuntimeException e) {
                    errors.add(e.getMessage());
                }
            }
        } finally {
            root.setLevel(before);
            root.detachAppender(logs);
        }
        assertEquals(4, errors.size());
        assertFalse(logs.list.isEmpty(), "the failures were logged");
        List<String> texts = new ArrayList<>(errors);
        logs.list.forEach(e -> {
            texts.add(e.getFormattedMessage());
            if (e.getThrowableProxy() != null) {
                texts.add(e.getThrowableProxy().getMessage());
            }
        });
        for (String text : texts) {
            assertFalse(text.contains(key) || text.contains("a@example.com") || text.contains("b@example.com"), text);
        }
        assertFalse(Config.load(Map.of("NOVU_API_KEY", key)).toString().contains(key));
    }

    @Test
    void whenNovuHangsACriticalEmailFallsBackToSmtp() throws Exception {
        HttpServer hanging = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        hanging.createContext("/", ex -> {
            await();
            ex.close();
        });
        List<Notification> smtp = Collections.synchronizedList(new ArrayList<>());
        NotificationProvider email = Providers.fallback(Providers.novu(start(hanging), "k", "w", Duration.ofMillis(300)),
                new NotificationProvider() {
                    @Override public void send(Notification n) { smtp.add(n); }
                    @Override public String name() { return "email"; }
                });
        PolicyEngine engine = new PolicyEngine(List.of(new Rule("1", "advisory", "",
                new Rule.Condition("github", "security_advisory", ""),
                new Rule.Outcome("critical", "security vulnerability detected", true), false, true)));
        try (var all = Providers.all(List.of(email))) {
            Event sent = new Pipeline(engine, all, new InMemoryEventRepository(Clock.systemUTC()))
                    .withCriticalTargets(new Targets(List.of("oncall@example.com"), null, null))
                    .handle(new Event("c1", "github", "security_advisory", "acme/api", new java.util.LinkedHashMap<>()));

            assertEquals(Status.SENT, sent.getDecisionState().getStatus());
            assertEquals(1, smtp.size());
            assertEquals(List.of("oncall@example.com"), smtp.get(0).targets().email());
        }
    }

    @Test
    void whenNovuDoesNotProcessTheTriggerACriticalEmailGoesToSmtpInline() throws Exception {
        List<Notification> smtp = Collections.synchronizedList(new ArrayList<>());
        NotificationProvider email = Providers.fallback(
                Providers.novu(replying("{\"data\":{\"acknowledged\":true,\"status\":\"trigger_not_active\"}}"), "k", "w"),
                new NotificationProvider() {
                    @Override public void send(Notification n) { smtp.add(n); }
                    @Override public String name() { return "email"; }
                });
        PolicyEngine engine = new PolicyEngine(List.of(new Rule("1", "advisory", "",
                new Rule.Condition("github", "security_advisory", ""),
                new Rule.Outcome("critical", "security vulnerability detected", true), false, true)));
        try (var all = Providers.all(List.of(email))) {
            Event sent = new Pipeline(engine, all, new InMemoryEventRepository(Clock.systemUTC()))
                    .withCriticalTargets(new Targets(List.of("oncall@example.com"), null, null))
                    .handle(new Event("c1", "github", "security_advisory", "acme/api", new java.util.LinkedHashMap<>()));

            assertEquals(Status.SENT, sent.getDecisionState().getStatus());
            assertEquals(1, smtp.size());
        }
    }

    @Test
    void closingTheFanOutLetsAnInFlightSendFinish() throws Exception {
        CountDownLatch started = new CountDownLatch(1);
        CountDownLatch finish = new CountDownLatch(1);
        List<String> done = Collections.synchronizedList(new ArrayList<>());
        List<Throwable> failed = Collections.synchronizedList(new ArrayList<>());
        var all = Providers.all(List.of(new NotificationProvider() {
            @Override public void send(Notification n) {
                started.countDown();
                try {
                    finish.await(5, TimeUnit.SECONDS);
                } catch (InterruptedException e) {
                    throw new PortException("interrupted", e);
                }
                done.add(n.title());
            }
            @Override public String name() { return "slow"; }
        }));
        Thread sender = new Thread(() -> {
            try {
                all.send(one());
            } catch (RuntimeException e) {
                failed.add(e);
            }
        });
        sender.start();
        assertTrue(started.await(2, TimeUnit.SECONDS));

        all.close();
        finish.countDown();
        sender.join(5000);

        assertFalse(sender.isAlive());
        assertEquals(List.of("t"), done);
        assertTrue(failed.isEmpty(), failed.toString());
        assertThrows(RejectedExecutionException.class, () -> all.send(one()));
    }

    // ---- settings and wiring -----------------------------------------------------------------------------------

    @Test
    void novuIsOffByDefaultWithGosDefaults() {
        Config c = Config.load(Map.of("DEFAULT_NOTIFY_EMAIL", "a@x.com"));
        assertFalse(c.novu().enabled());
        assertEquals("https://api.novu.co", c.novu().apiUrl());
        assertEquals("attention-orchestration", c.novu().workflowId());
        assertFalse(c.emailConfigured());
        assertTrue(c.targets().email().isEmpty());
    }

    @Test
    void aKeyAloneConfiguresEmail() {
        Config c = Config.load(Map.of("NOVU_API_KEY", " k ", "NOVU_API_URL", "http://novu.local:3000",
                "NOVU_WORKFLOW_ID", "wf", "DEFAULT_NOTIFY_EMAIL", "a@x.com"));
        assertEquals("k", c.novu().apiKey());
        assertEquals("http://novu.local:3000", c.novu().apiUrl());
        assertEquals("wf", c.novu().workflowId());
        assertFalse(c.smtpConfigured());
        assertEquals(List.of("a@x.com"), c.targets().email());
    }

    @Test
    void anAddressThatIsNotHttpStopsTheStart() {
        for (String url : List.of("ftp://x", "api.novu.co", "https://", "http://bad url")) {
            var e = assertThrows(Config.InvalidConfigException.class,
                    () -> Config.load(Map.of("NOVU_API_URL", url)), url);
            assertEquals("NOVU_API_URL must be an http or https address", e.getMessage());
        }
    }

    @Test
    void exactlyOneProviderOwnsEmail() {
        Map<String, String> smtp = Map.of("SMTP_HOST", "h", "SMTP_SENDER", "s@x.com");
        Map<String, String> both = new java.util.HashMap<>(smtp);
        both.put("NOVU_API_KEY", "k");
        assertEquals("email", emailOwner(smtp));
        assertEquals("novu", emailOwner(Map.of("NOVU_API_KEY", "k")));
        assertEquals("novu>email", emailOwner(both));
        try (var channels = Main.channels(Config.load(Map.of()))) {
            assertFalse(channels.byChannel().containsKey(Targets.EMAIL));
        }
    }

    private static String emailOwner(Map<String, String> env) {
        try (var channels = Main.channels(Config.load(env))) {
            String name = channels.byChannel().get(Targets.EMAIL).name();
            assertEquals("webhook+" + name, channels.provider().name());
            return name;
        }
    }

    // ---- the queue ---------------------------------------------------------------------------------------------

    private Delivery.Job dispatchThrough(int status, Instant now) throws IOException {
        var store = new MemoryStores.Deliveries();
        store.enqueue(Delivery.Job.pending("e1", "email", "standard", "t", "m", "g", now));
        NotificationProvider novu = Providers.novu(server(new ArrayList<>(Collections.emptyList()), status), "k", "w");
        new Dispatcher(store, new Targets(List.of("a@x.com"), null, null), Map.of("email", novu),
                Clock.fixed(now, ZoneOffset.UTC), 5, Duration.ofSeconds(30)).runOnce();
        return store.list(1).get(0);
    }

    @Test
    void aRefusedTriggerIsDeadLetteredAtOnceAndAnUnavailableNovuIsRetried() throws Exception {
        Instant now = Instant.parse("2026-01-01T10:00:00Z");
        Delivery.Job refused = dispatchThrough(400, now);
        assertEquals(Delivery.Status.DEAD, refused.status());
        assertEquals(1, refused.attempts());
        assertEquals("novu refused the trigger (status 400)", refused.lastError());

        Delivery.Job later = dispatchThrough(503, now);
        assertEquals(Delivery.Status.PENDING, later.status());
        assertEquals(now.plusSeconds(30), later.nextAttemptAt());
    }
}
