package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.InboxItems.State;
import com.agentpulse.notification.application.InboxItems.TrailRow;
import com.agentpulse.notification.application.Insights;
import com.agentpulse.notification.application.Notify;
import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports.EventRepository;
import com.agentpulse.notification.application.Ports.InboxStateReader;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.ReservationState;
import com.agentpulse.notification.application.Ports.ReserveResult;
import com.agentpulse.notification.application.RulesService;
import com.agentpulse.notification.domain.Attention;
import com.agentpulse.notification.domain.Event;
import com.agentpulse.notification.infrastructure.Config;
import com.agentpulse.notification.infrastructure.InboxStateStores;
import com.agentpulse.notification.infrastructure.MemoryStores;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

class InsightsApiTest {
    private static final ObjectMapper JSON = new ObjectMapper();
    private static final Instant NOW = Instant.parse("2026-06-10T12:00:00Z");

    private final HttpClient client = HttpClient.newHttpClient();
    private HttpServer server;
    private String base;

    @AfterEach
    void stop() {
        if (server != null) {
            server.stop(0);
        }
    }

    /** Serves the given events and refuses every write, so a test that passes proves these paths only read. */
    private static final class ReadOnlyEvents implements EventRepository {
        private final List<Event> events;

        private ReadOnlyEvents(Event... events) {
            this.events = List.of(events);
        }

        @Override
        public void save(Event event) {
            throw new AssertionError("insights must not write");
        }

        @Override
        public boolean exists(String id) {
            throw new AssertionError("insights must not look up single events");
        }

        @Override
        public List<Event> listRecent(int limit) {
            assertEquals(1000, limit, "the same window as Go");
            return events;
        }

        @Override
        public ReservationState lookup(String id) {
            throw new AssertionError("insights must not look up single events");
        }

        @Override
        public ReserveResult reserve(Event event, Duration lease) {
            throw new AssertionError("insights must not write");
        }

        @Override
        public void complete(Event event) {
            throw new AssertionError("insights must not write");
        }

        @Override
        public void release(Event event) {
            throw new AssertionError("insights must not write");
        }
    }

    private static Event event(String id, String attentionClass, Instant at) {
        Event e = new Event(id, "github", "push", "", Map.of());
        e.setAttentionClass(attentionClass);
        e.setCreatedAt(at);
        return e;
    }

    /** {@code states} null starts the service without insights. */
    private void start(EventRepository events, InboxStateReader states) throws Exception {
        Config config = Config.load(Map.of("API_KEY", "k"));
        NotificationProvider provider = new NotificationProvider() {
            @Override public void send(Notification n) { }
            @Override public String name() { return "test"; }
        };
        PolicyEngine engine = new PolicyEngine(List.of());
        HttpApi api = new HttpApi(config, new Pipeline(engine, provider, events), events,
                new Notify.Service(config.notifyLimits(), provider),
                new RulesService(new MemoryStores.Rules(), engine, List.of()), new MemoryStores.Deliveries(),
                Clock.systemUTC());
        if (states != null) {
            api.withInsights(new Insights.Service(events, states, Clock.fixed(NOW, ZoneOffset.UTC)));
        }
        server = api.start(0);
        base = "http://localhost:" + server.getAddress().getPort();
    }

    private HttpResponse<String> get(String path) throws Exception {
        return client.send(HttpRequest.newBuilder(URI.create(base + path)).header("X-API-Key", "k").build(),
                HttpResponse.BodyHandlers.ofString());
    }

    @Test
    void writesNumbersTimesAndNullsAsGoDoes() throws Exception {
        start(new ReadOnlyEvents(event("a", Attention.CRITICAL, NOW.minusSeconds(60)),
                event("b", Attention.STANDARD, NOW.minusSeconds(90)),
                event("c", Attention.BACKGROUND, NOW.minusSeconds(120))), new InboxStateStores.Memory());
        String body = get("/api/analytics?range=24h").body();
        JsonNode got = JSON.readTree(body);
        assertTrue(body.contains("\"heldBackPercent\":100,"), body);
        assertTrue(body.contains("\"medianReadSeconds\":null"), body);
        assertEquals("2026-06-09T12:00:00Z", got.get("from").asText());
        assertEquals("2026-06-10T12:00:00Z", got.get("to").asText());
        assertEquals(24, got.get("series").size());
        assertEquals("2026-06-09T12:00:00Z", got.get("series").get(0).get("start").asText());
        assertEquals(1, got.get("series").get(23).get("critical").asInt());
    }

    @Test
    void writesAFractionAsItIs() throws Exception {
        Event sent = event("a", Attention.STANDARD, NOW);
        com.agentpulse.notification.domain.DecisionState d = new com.agentpulse.notification.domain.DecisionState("r", "");
        d.setStatus("sent");
        sent.setDecisionState(d);
        start(new ReadOnlyEvents(sent, event("b", Attention.STANDARD, NOW), event("c", Attention.STANDARD, NOW)),
                new InboxStateStores.Memory());
        assertEquals(200.0 / 3, JSON.readTree(get("/api/analytics").body()).get("attention").get("heldBackPercent").asDouble());
    }

    @Test
    void showsActionsAndLeavesEmptyFieldsOut() throws Exception {
        start(new ReadOnlyEvents(event("a", Attention.STANDARD, NOW.minusSeconds(60))), new InboxStateReader() {
            @Override public Map<String, State> all() { return Map.of(); }
            @Override public List<TrailRow> recentTrail(int limit) {
                assertEquals(50, limit);
                return List.of(new TrailRow("a", "snooze", "until later", NOW));
            }
        });
        JsonNode entries = JSON.readTree(get("/api/activity").body()).get("entries");
        JsonNode action = entries.get(0);
        assertEquals("action", action.get("kind").asText());
        assertEquals("snooze", action.get("step").asText());
        assertEquals("until later", action.get("detail").asText());
        assertFalse(action.has("outcome"));
        assertFalse(action.has("repository"));
        JsonNode received = entries.get(1);
        assertEquals("recorded", received.get("outcome").asText());
        assertFalse(received.has("reason"));
        assertFalse(received.has("step"));
    }

    @Test
    void readsTheLimitAsGoDoes() throws Exception {
        start(new ReadOnlyEvents(), new InboxStateStores.Memory());
        assertEquals(200, get("/api/activity?limit=%2B5").statusCode());
        // A plus sign is a space in a query, and a digit outside ASCII is not a number to Go.
        for (String bad : new String[] {"+5", "%D9%A5", "1.5"}) {
            HttpResponse<String> answer = get("/api/activity?limit=" + bad);
            assertEquals(400, answer.statusCode(), bad);
            assertTrue(answer.body().contains("whole number"), answer.body());
        }
    }

    @Test
    void aFailedReadAnswers500WithoutTheCause() throws Exception {
        start(new ReadOnlyEvents(), new InboxStateReader() {
            @Override public Map<String, State> all() { throw new IllegalStateException("secret cause"); }
            @Override public List<TrailRow> recentTrail(int limit) { return List.of(); }
        });
        for (String path : new String[] {"/api/analytics", "/api/activity"}) {
            HttpResponse<String> answer = get(path);
            assertEquals(500, answer.statusCode(), path);
            assertEquals("{\"error\":\"internal error\"}", answer.body());
        }
    }

    @Test
    void answers503WhenNotWired() throws Exception {
        start(new ReadOnlyEvents(), null);
        for (String path : new String[] {"/api/analytics", "/api/activity"}) {
            HttpResponse<String> answer = get(path);
            assertEquals(503, answer.statusCode(), path);
            assertTrue(answer.body().contains("insights are not available"), answer.body());
        }
    }
}
