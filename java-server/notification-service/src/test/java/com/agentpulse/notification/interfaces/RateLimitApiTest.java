package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.Notify;
import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.RulesService;
import com.agentpulse.notification.domain.Predicate;
import com.agentpulse.notification.domain.Rule;
import com.agentpulse.notification.infrastructure.Config;
import com.agentpulse.notification.infrastructure.InMemoryEventRepository;
import com.agentpulse.notification.infrastructure.MemoryStores;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Clock;
import java.time.Instant;
import java.time.ZoneId;
import java.time.ZoneOffset;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Milestone 45e: inbound rate limits over HTTP, the same answers as the Go service. */
class RateLimitApiTest {
    private static final String KEY = "k";
    private static final String SECRET = "s";
    private static final String LIMITED = "{\"error\":\"rate limit exceeded\"}";
    private final HttpClient client = HttpClient.newHttpClient();
    private final List<Notification> sent = new CopyOnWriteArrayList<>();
    private final InMemoryEventRepository repository = new InMemoryEventRepository(Clock.systemUTC());
    private HttpServer server;
    private String base;

    /** A clock that only the test moves, so a refill is exact. */
    private static final class Manual extends Clock {
        private volatile Instant now = Instant.parse("2027-01-01T00:00:00Z");

        @Override public ZoneId getZone() { return ZoneOffset.UTC; }
        @Override public Clock withZone(ZoneId zone) { return this; }
        @Override public Instant instant() { return now; }
    }

    private final Manual clock = new Manual();

    @AfterEach
    void stop() {
        if (server != null) {
            server.stop(0);
        }
    }

    private void start(Map<String, String> extra) throws Exception {
        start(extra, List.of());
    }

    private void start(Map<String, String> extra, List<Rule> extraRules) throws Exception {
        Map<String, String> env = new java.util.HashMap<>(Map.of("API_KEY", KEY, "GITHUB_WEBHOOK_SECRET", SECRET));
        env.putAll(extra);
        Config config = Config.load(env);
        NotificationProvider provider = new NotificationProvider() {
            @Override public void send(Notification n) { sent.add(n); }
            @Override public String name() { return "spy"; }
        };
        PolicyEngine engine = new PolicyEngine(extraRules);
        Pipeline pipeline = new Pipeline(engine, provider, repository);
        server = new HttpApi(config, pipeline, repository, new Notify.Service(config.notifyLimits(), provider),
                new RulesService(new MemoryStores.Rules(), engine, extraRules), new MemoryStores.Deliveries(), clock).start(0);
        base = "http://localhost:" + server.getAddress().getPort();
    }

    private HttpResponse<String> call(String method, String path, String key, String body) throws Exception {
        HttpRequest.Builder b = HttpRequest.newBuilder(URI.create(base + path))
                .method(method, HttpRequest.BodyPublishers.ofString(body == null ? "" : body));
        if (key != null) {
            b.header("X-API-Key", key);
        }
        return client.send(b.build(), HttpResponse.BodyHandlers.ofString());
    }

    private HttpResponse<String> event(String id, String key) throws Exception {
        return call("POST", "/api/events", key, "{\"id\":\"" + id + "\",\"eventType\":\"tool.call.failed\"}");
    }

    private HttpResponse<String> webhook(String type, String delivery) throws Exception {
        byte[] body = "{\"action\":\"published\",\"repository\":{\"full_name\":\"acme/web\"}}".getBytes();
        HttpRequest r = HttpRequest.newBuilder(URI.create(base + "/webhooks/github"))
                .header("X-GitHub-Event", type).header("X-GitHub-Delivery", delivery)
                .header("X-Hub-Signature-256", Signature.sign(SECRET, body))
                .POST(HttpRequest.BodyPublishers.ofByteArray(body)).build();
        return client.send(r, HttpResponse.BodyHandlers.ofString());
    }

    private static void assertLimited(HttpResponse<String> r) {
        assertEquals(429, r.statusCode(), r.body());
        assertEquals(LIMITED, r.body());
        assertTrue(r.headers().firstValue("Retry-After").isPresent(), "Retry-After is set");
    }

    @Test
    void everyGroupAnswers429AfterItsLimit() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "2"));
        for (int i = 0; i < 2; i++) {
            assertEquals(202, event("e" + i, KEY).statusCode());
            assertEquals(202, call("POST", "/notify", KEY, "{\"agent\":{\"name\":\"b\"},\"title\":\"t\"}").statusCode());
            assertEquals(200, call("GET", "/api/traces", KEY, null).statusCode());
            assertEquals(200, call("POST", "/api/mcp", KEY, "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}").statusCode());
        }
        assertLimited(event("e9", KEY));
        assertLimited(call("GET", "/api/events", KEY, null));
        assertLimited(call("POST", "/notify", KEY, "{\"agent\":{\"name\":\"b\"},\"title\":\"t\"}"));
        assertLimited(call("GET", "/api/traces", KEY, null));
        assertLimited(call("GET", "/api/traces/none", KEY, null));
        assertLimited(call("POST", "/api/mcp", KEY, "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}"));
    }

    @Test
    void retryAfterIsTheSecondsUntilTheNextToken() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "2"));
        event("a", KEY);
        event("b", KEY);
        HttpResponse<String> refused = event("c", KEY);
        assertEquals("30", refused.headers().firstValue("Retry-After").orElse(""));
        clock.now = clock.now.plusSeconds(30);
        assertEquals(202, event("c", KEY).statusCode(), "a token came back");
    }

    @Test
    void aWrongKeyIs401BeforeTheLimitAndUsesNoToken() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "1"));
        for (int i = 0; i < 3; i++) {
            assertEquals(401, event("w" + i, "wrong").statusCode());
        }
        assertEquals(202, event("ok", KEY).statusCode(), "the wrong keys used no token");
        assertEquals(401, event("w9", "wrong").statusCode(), "a wrong key is 401 when the bucket is empty");
        assertLimited(event("ok2", KEY));
    }

    @Test
    void healthAndMetricsAreNeverLimited() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "1"));
        for (int i = 0; i < 4; i++) {
            assertEquals(200, call("GET", "/health", null, null).statusCode());
            assertEquals(200, call("GET", "/healthz", null, null).statusCode());
            assertEquals(200, call("GET", "/metrics", KEY, null).statusCode());
        }
    }

    @Test
    void theConsoleEventListIsNotLimited() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "1"));
        for (int i = 0; i < 4; i++) {
            assertEquals(200, call("GET", "/events", KEY, null).statusCode());
        }
    }

    @Test
    void eachGroupHasItsOwnBucket() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "1"));
        assertEquals(202, event("one", KEY).statusCode());
        assertLimited(event("two", KEY));
        assertEquals(202, webhook("security_advisory", "g1").statusCode(), "the webhook has its own bucket");
        assertEquals(202, call("POST", "/notify", KEY, "{\"agent\":{\"name\":\"b\"},\"title\":\"t\"}").statusCode());
    }

    @Test
    void aLimitedWebhookIsRefusedAfterTheSignatureCheck() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "1"));
        assertEquals(202, webhook("push", "p1").statusCode());
        assertLimited(webhook("push", "p2"));
        HttpRequest bad = HttpRequest.newBuilder(URI.create(base + "/webhooks/github"))
                .header("X-GitHub-Event", "push").header("X-Hub-Signature-256", "sha256=00")
                .POST(HttpRequest.BodyPublishers.ofString("{}")).build();
        assertEquals(401, client.send(bad, HttpResponse.BodyHandlers.ofString()).statusCode(),
                "a bad signature is 401 even when the bucket is empty");
    }

    @Test
    void aRefusedRequestStoresAndSendsNothingAndNeverReadsTheBody() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "1"));
        assertEquals(202, event("one", KEY).statusCode());
        int stored = repository.listRecent(100).size();
        // A body that is not JSON would be a 400. A refused request is a 429, so the body was not read.
        HttpResponse<String> refused = call("POST", "/api/events", KEY, "not json at all");
        assertLimited(refused);
        assertEquals(stored, repository.listRecent(100).size(), "nothing stored");
        assertTrue(sent.isEmpty(), "nothing sent");
        assertLimited(call("POST", "/api/events", KEY, "{\"id\":\"crit\",\"eventType\":\"security_advisory\"}"));
        assertEquals(stored, repository.listRecent(100).size());
    }

    @Test
    void zeroTurnsTheLimitOff() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "0"));
        for (int i = 0; i < 20; i++) {
            assertEquals(202, event("f" + i, KEY).statusCode());
        }
    }

    @Test
    void theSettingIsCheckedAtStart() {
        assertEquals(600, Config.load(Map.of()).rateLimitPerMinute(), "the default is the same as in Go");
        assertEquals(1_000_000, Config.load(Map.of("RATE_LIMIT_PER_MINUTE", "1000000")).rateLimitPerMinute());
        for (String bad : List.of("-1", "1000001", "many", "1.5")) {
            Config.InvalidConfigException e = assertThrows(Config.InvalidConfigException.class,
                    () -> Config.load(Map.of("RATE_LIMIT_PER_MINUTE", bad)), bad);
            assertTrue(e.getMessage().contains("RATE_LIMIT_PER_MINUTE"), e.getMessage());
        }
    }

    /** A rule that makes the step "deploy.failed" with severity critical a critical event, and a critical advisory rule. */
    private static List<Rule> criticalRules() {
        return List.of(
                new Rule("r1", "agent critical", "", new Rule.Condition("agent", "deploy.failed", "",
                        List.of(new Predicate("severity", "eq", "critical"))),
                        new Rule.Outcome("critical", "the agent reported a critical step", false), false, false),
                new Rule("r2", "advisory", "", new Rule.Condition("github", "security_advisory", ""),
                        new Rule.Outcome("critical", "security vulnerability detected", true), false, true));
    }

    private HttpResponse<String> criticalStep(String id) throws Exception {
        return call("POST", "/api/events", KEY,
                "{\"id\":\"" + id + "\",\"eventType\":\"deploy.failed\",\"severity\":\"critical\"}");
    }

    private HttpResponse<String> mcpCritical(String id) throws Exception {
        return call("POST", "/api/mcp", KEY, "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"publish_event\","
                + "\"arguments\":{\"id\":\"" + id + "\",\"eventType\":\"deploy.failed\",\"severity\":\"critical\"}}}");
    }

    private static final String NOTIFY = "{\"agent\":{\"name\":\"b\"},\"title\":\"t\"}";

    private static void assertCriticalSent(HttpResponse<String> r) {
        assertEquals(202, r.statusCode(), r.body());
        assertTrue(r.body().contains("\"attentionClass\":\"critical\""), r.body());
        assertTrue(r.body().contains("\"status\":\"sent\""), r.body());
    }

    @Test
    void criticalEventWithinItsLimitIsDeliveredInlineDuringAFlood() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "2"), criticalRules());
        for (int i = 0; i < 4; i++) {
            event("flood-" + i, KEY);
            call("POST", "/notify", KEY, NOTIFY);
        }
        assertLimited(event("flood-x", KEY));
        assertLimited(call("POST", "/notify", KEY, NOTIFY));
        int before = sent.size();
        HttpResponse<String> answer = webhook("security_advisory", "flood-crit");
        assertCriticalSent(answer);
        assertEquals(before + 1, sent.size(), "in the notification provider before the response returned");
    }

    @Test
    void criticalEventOnItsLastTokenIsDeliveredInlineOnEveryIngestRoute() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "2"), criticalRules());
        // Each route: the first request takes one token. The critical request takes the last one.
        assertEquals(202, event("std-1", KEY).statusCode());
        int before = sent.size();
        assertCriticalSent(criticalStep("last-events"));
        assertEquals(before + 1, sent.size(), "/api/events sent inline");

        assertEquals(202, call("POST", "/notify", KEY, NOTIFY).statusCode());
        before = sent.size();
        assertEquals(202, call("POST", "/notify", KEY, NOTIFY).statusCode());
        assertEquals(before + 1, sent.size(), "/notify sent inline");

        assertEquals(200, call("POST", "/api/mcp", KEY, "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}").statusCode());
        before = sent.size();
        HttpResponse<String> mcp = mcpCritical("last-mcp");
        assertEquals(200, mcp.statusCode(), mcp.body());
        assertTrue(mcp.body().contains("critical"), mcp.body());
        assertEquals(before + 1, sent.size(), "MCP sent inline");

        assertEquals(202, webhook("push", "std-push").statusCode());
        before = sent.size();
        assertCriticalSent(webhook("security_advisory", "last-hook"));
        assertEquals(before + 1, sent.size(), "the webhook sent inline");
    }

    @Test
    void refusedCriticalEventIsDeliveredOnRetryAfterTheWait() throws Exception {
        start(Map.of("RATE_LIMIT_PER_MINUTE", "1"), criticalRules());
        assertEquals(202, event("std-1", KEY).statusCode());
        assertEquals(202, webhook("push", "std-push").statusCode());
        int before = sent.size();

        HttpResponse<String> refused = criticalStep("retry-events");
        assertLimited(refused);
        HttpResponse<String> refusedHook = webhook("security_advisory", "retry-hook");
        assertLimited(refusedHook);
        assertEquals(before, sent.size(), "a refused critical event is not delivered, stored or held");
        assertFalse(repository.listRecent(100).stream().anyMatch(e -> e.getId().startsWith("retry-")));

        clock.now = clock.now.plusSeconds(Long.parseLong(refused.headers().firstValue("Retry-After").orElseThrow()));
        assertCriticalSent(criticalStep("retry-events"));
        clock.now = clock.now.plusSeconds(Long.parseLong(refusedHook.headers().firstValue("Retry-After").orElseThrow()));
        assertCriticalSent(webhook("security_advisory", "retry-hook"));
        assertEquals(before + 2, sent.size(), "both arrive on the retry");
    }
}
