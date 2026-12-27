package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.Notify;
import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.RulesService;
import com.agentpulse.notification.infrastructure.Config;
import com.agentpulse.notification.infrastructure.InMemoryEventRepository;
import com.agentpulse.notification.infrastructure.MemoryStores;
import com.agentpulse.notification.infrastructure.Metrics;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Clock;
import java.util.List;
import java.util.Map;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** What the shared contract does not cover for {@code /metrics}, {@code /healthz} and the Bearer form of the key. */
class MetricsApiTest {
    private final HttpClient client = HttpClient.newHttpClient();
    private HttpServer server;
    private String base;

    @AfterEach
    void stop() {
        if (server != null) {
            server.stop(0);
        }
    }

    private void start(Map<String, String> settings, Metrics metrics) throws IOException {
        NotificationProvider ok = new NotificationProvider() {
            @Override public void send(Notification n) { }
            @Override public String name() { return "ok"; }
        };
        Config config = Config.load(settings);
        InMemoryEventRepository events = new InMemoryEventRepository(Clock.systemUTC());
        PolicyEngine engine = new PolicyEngine(List.of());
        HttpApi api = new HttpApi(config, new Pipeline(engine, ok, events), events,
                new Notify.Service(config.notifyLimits(), ok), new RulesService(new MemoryStores.Rules(), engine, List.of()),
                new MemoryStores.Deliveries(), Clock.systemUTC());
        if (metrics != null) {
            api.withMetrics(metrics);
        }
        server = api.start(0);
        base = "http://localhost:" + server.getAddress().getPort();
    }

    private HttpResponse<String> send(String method, String path, String... headers) throws Exception {
        HttpRequest.Builder b = HttpRequest.newBuilder(URI.create(base + path))
                .method(method, HttpRequest.BodyPublishers.noBody());
        if (headers.length > 0) {
            b.headers(headers);
        }
        return client.send(b.build(), HttpResponse.BodyHandlers.ofString());
    }

    @Test
    void metricsNeedsTheKeyAndAnswersOnlyGet() throws Exception {
        start(Map.of("API_KEY", "k"), null);
        assertEquals(401, send("GET", "/metrics").statusCode());
        assertEquals(401, send("GET", "/metrics", "Authorization", "Bearer nope").statusCode());
        assertEquals(401, send("GET", "/metrics", "Authorization", "Bearerk").statusCode());
        HttpResponse<String> ok = send("GET", "/metrics", "Authorization", "BEARER  k ");
        assertEquals(200, ok.statusCode());
        assertEquals("text/plain; version=0.0.4; charset=utf-8", ok.headers().firstValue("Content-Type").orElse(""));
        HttpResponse<String> put = send("PUT", "/metrics", "X-API-Key", "k");
        assertEquals(405, put.statusCode());
        assertEquals("GET", put.headers().firstValue("Allow").orElse(""));
    }

    @Test
    void metricsFailsClosedWithoutAConfiguredKey() throws Exception {
        start(Map.of(), null);
        HttpResponse<String> r = send("GET", "/metrics", "Authorization", "Bearer anything");
        assertEquals(503, r.statusCode());
        assertTrue(r.body().contains("api key not configured"));
    }

    @Test
    void requestsAreCountedByRouteAndUnknownPathsAreNot() throws Exception {
        start(Map.of("API_KEY", "k"), null);
        send("GET", "/nope");
        send("DELETE", "/api/rules/secret-id");
        send("GET", "/health");
        String text = send("GET", "/metrics", "X-API-Key", "k").body();
        assertTrue(text.contains("http_requests_total{route=\"/api/rules\",code=\"4xx\"} 1\n"), text);
        assertTrue(text.contains("http_requests_total{route=\"/health\",code=\"2xx\"} 1\n"), text);
        assertFalse(text.contains("route=\"other\""), text);
        assertFalse(text.contains("secret-id"), text);
    }

    @Test
    void healthzIsHealthWithoutAKeyOrATrace() throws Exception {
        start(Map.of("API_KEY", "k"), null);
        HttpResponse<String> health = send("GET", "/health");
        HttpResponse<String> healthz = send("GET", "/healthz");
        assertEquals(200, healthz.statusCode());
        assertEquals(health.body(), healthz.body());
        assertTrue(healthz.headers().firstValue("traceparent").isEmpty());
    }

    @Test
    void anUnreadableQueueStillAnswers200WithoutTheGauge() throws Exception {
        start(Map.of("API_KEY", "k"), new Metrics().withQueueDepth(() -> {
            throw new IllegalStateException("db down");
        }));
        HttpResponse<String> r = send("GET", "/metrics", "X-API-Key", "k");
        assertEquals(200, r.statusCode());
        assertTrue(r.body().contains("# TYPE span_export_spans_total counter"));
        assertFalse(r.body().contains("delivery_queue_jobs"));
    }
}
