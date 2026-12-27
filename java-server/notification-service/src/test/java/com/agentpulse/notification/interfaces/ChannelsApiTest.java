package com.agentpulse.notification.interfaces;

import ch.qos.logback.classic.Logger;
import ch.qos.logback.classic.spi.ILoggingEvent;
import ch.qos.logback.core.read.ListAppender;
import com.agentpulse.notification.Main;
import com.agentpulse.notification.application.Accounts;
import com.agentpulse.notification.application.Channels;
import com.agentpulse.notification.application.Notify;
import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.RulesService;
import com.agentpulse.notification.infrastructure.Config;
import com.agentpulse.notification.infrastructure.InMemoryEventRepository;
import com.agentpulse.notification.infrastructure.MemoryAccountStore;
import com.agentpulse.notification.infrastructure.MemoryStores;
import com.agentpulse.notification.infrastructure.Providers;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.slf4j.LoggerFactory;

import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

class ChannelsApiTest {
    private static final ObjectMapper JSON = new ObjectMapper();
    private static final String PASSWORD = "correct horse battery";
    private static final String SECRET = "T000/B000/VERYSECRETPATH";
    private static final Map<String, String> KEY = Map.of("X-API-Key", "k");

    private final HttpClient client = HttpClient.newHttpClient();
    private final MemoryStores.Deliveries deliveries = new MemoryStores.Deliveries();
    private final InMemoryEventRepository events = new InMemoryEventRepository(Clock.systemUTC());
    private Main.Channels channels;
    private HttpServer server;
    private String base;

    @AfterEach
    void stop() {
        if (server != null) {
            server.stop(0);
        }
        if (channels != null) {
            channels.close();
        }
    }

    /** {@code provider} null means the delivery side built from the settings, as the service builds it. */
    private void start(Map<String, String> env, NotificationProvider provider, boolean withTester) throws Exception {
        Config config = Config.load(env);
        if (provider == null) {
            channels = Main.channels(config);
            provider = channels.provider();
        }
        PolicyEngine engine = new PolicyEngine(List.of());
        RulesService rules = new RulesService(new MemoryStores.Rules(), engine, List.of());
        Accounts.Service accounts = new Accounts.Service(new MemoryAccountStore(), Duration.ofHours(1), Clock.systemUTC());
        accounts.bootstrap("admin@corp.com", PASSWORD);
        Channels.Settings settings = Main.channelSettings(config);
        Channels.Tester tester = withTester
                ? new Channels.Tester(provider, settings, Channels.TEST_GAP, Clock.systemUTC()) : null;
        server = new HttpApi(config, new Pipeline(engine, provider, events), events,
                new Notify.Service(config.notifyLimits(), provider), rules, deliveries, Clock.systemUTC(), accounts)
                .withChannels(settings, tester).start(0);
        base = "http://localhost:" + server.getAddress().getPort();
    }

    private static Map<String, String> smsEnv() {
        return new HashMap<>(Map.of("API_KEY", "k", "SMS_GATEWAY", "mock", "SMS_RECIPIENTS", "+14155550100",
                "SMS_DAILY_LIMIT", "1", "NOTIFY_STANDARD_CHANNELS", "sms"));
    }

    private HttpResponse<String> call(String method, String path, String body, Map<String, String> headers)
            throws Exception {
        HttpRequest.Builder b = HttpRequest.newBuilder(URI.create(base + path))
                .method(method, HttpRequest.BodyPublishers.ofString(body));
        headers.forEach(b::header);
        return client.send(b.build(), HttpResponse.BodyHandlers.ofString());
    }

    private void expect(int status, String error, String method, String path, Map<String, String> headers)
            throws Exception {
        HttpResponse<String> r = call(method, path, "", headers);
        assertEquals(status, r.statusCode(), r.body());
        assertEquals(error, JSON.readTree(r.body()).get("error").asText());
    }

    private Map<String, String> signIn(String email, boolean csrf) throws Exception {
        HttpResponse<String> r = call("POST", "/api/auth/login",
                "{\"email\":\"" + email + "\",\"password\":\"" + PASSWORD + "\"}", Map.of());
        String cookie = r.headers().firstValue("Set-Cookie").orElseThrow();
        Map<String, String> out = new HashMap<>(Map.of("Cookie", cookie.substring(0, cookie.indexOf(';'))));
        if (csrf) {
            out.put("X-CSRF-Token", JSON.readTree(r.body()).get("csrfToken").asText());
        }
        return out;
    }

    @Test
    void theListOmitsWhatIsEmptyAndAnswersOnlyGet() throws Exception {
        start(smsEnv(), null, true);
        HttpResponse<String> r = call("GET", "/api/channels/", "", KEY);
        assertEquals(200, r.statusCode(), r.body());
        JsonNode list = JSON.readTree(r.body()).get("channels");
        assertEquals(4, list.size());
        assertFalse(list.get(1).has("target") || list.get(1).has("mode"));
        assertEquals("+14*******00", list.get(3).get("target").asText());
        assertEquals("mock", list.get(3).get("mode").asText());
        assertEquals("[\"critical\",\"standard\"]", list.get(3).get("receives").toString());

        HttpResponse<String> post = call("POST", "/api/channels", "", KEY);
        assertEquals(405, post.statusCode());
        assertEquals("GET", post.headers().firstValue("Allow").orElse(""));
        expect(401, "missing or invalid api key", "GET", "/api/channels", Map.of());
        expect(404, "not found", "POST", "/api/channels/sms/test/x", KEY);
    }

    @Test
    void aTestNeedsAnAdminAndASessionNeedsItsCsrfToken() throws Exception {
        start(smsEnv(), null, true);
        assertEquals(201, call("POST", "/api/users",
                "{\"email\":\"m@corp.com\",\"role\":\"member\",\"password\":\"" + PASSWORD + "\"}", KEY).statusCode());
        Map<String, String> member = signIn("m@corp.com", true);
        assertEquals(200, call("GET", "/api/channels", "", member).statusCode(), "a member may read the list");
        expect(403, "admin access required", "POST", "/api/channels/sms/test", member);
        expect(405, "method not allowed", "GET", "/api/channels/sms/test", member);
        expect(403, "missing or invalid csrf token", "POST", "/api/channels/sms/test", signIn("admin@corp.com", false));
        assertEquals(200, call("POST", "/api/channels/sms/test", "", signIn("admin@corp.com", true)).statusCode(),
                "refused callers must not start the gap");
        HttpResponse<String> again = call("POST", "/api/channels/sms/test", "", KEY);
        assertEquals(429, again.statusCode());
        assertEquals("10", again.headers().firstValue("Retry-After").orElse(""));
        expect(404, "unknown channel", "POST", "/api/channels/pager/test", KEY);
        expect(409, "channel is not configured", "POST", "/api/channels/email/test", KEY);
    }

    @Test
    void unavailableAnswers503() throws Exception {
        start(smsEnv(), null, false);
        expect(503, "channel tests are not available", "POST", "/api/channels/sms/test", KEY);
        server.stop(0);
        channels.close();
        start(Map.of(), null, true);
        expect(503, "api key not configured", "GET", "/api/channels", Map.of());
        expect(503, "api key not configured", "POST", "/api/channels/sms/test", Map.of());
    }

    @Test
    void aChannelTestNeverTouchesTheQueueTheEventsOrTheSmsCap() throws Exception {
        start(smsEnv(), null, true);
        assertEquals(200, call("POST", "/api/channels/sms/test", "", KEY).statusCode());
        assertTrue(deliveries.list(10).isEmpty(), "nothing queued or logged");
        assertEquals(0, deliveries.countSent("sms", Instant.EPOCH), "the daily cap is not used");
        assertTrue(events.listRecent(10).isEmpty(), "the pipeline is not involved");
    }

    @Test
    void aFailedWebhookTestNeverLogsOrAnswersTheSecretPath() throws Exception {
        Logger root = (Logger) LoggerFactory.getLogger(org.slf4j.Logger.ROOT_LOGGER_NAME);
        ListAppender<ILoggingEvent> logs = new ListAppender<>();
        logs.start();
        root.addAppender(logs);
        try {
            // Without the private-address guard the send reaches the closed port and fails there. The second URL is
            // one java.net.URI refuses, and its exception text quotes it.
            start(Map.of("API_KEY", "k", "SLACK_WEBHOOK_URL", "http://127.0.0.1:1/services/" + SECRET,
                    "TEAMS_WEBHOOK_URL", "http://127.0.0.1:1/a b/" + SECRET),
                    Providers.all(List.of(Providers.webhook(false))), true);
            for (String id : List.of("slack", "teams")) {
                expect(502, "the test message could not be delivered; check the service logs", "POST",
                        "/api/channels/" + id + "/test", KEY);
            }
        } finally {
            root.detachAppender(logs);
        }
        List<String> lines = logs.list.stream()
                .map(e -> e.getFormattedMessage() + (e.getThrowableProxy() == null ? "" : e.getThrowableProxy().getMessage()))
                .toList();
        assertEquals(2, lines.stream().filter(l -> l.startsWith("channel test failed")).count(), lines.toString());
        assertTrue(lines.stream().noneMatch(l -> l.contains("VERYSECRET") || l.contains("/services/")), lines.toString());
    }
}
