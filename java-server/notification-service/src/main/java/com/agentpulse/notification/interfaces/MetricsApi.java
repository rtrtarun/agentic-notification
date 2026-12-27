package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.Delivery;
import com.agentpulse.notification.infrastructure.Metrics;
import com.sun.net.httpserver.HttpExchange;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;

/** {@code GET /metrics}: the Prometheus text format, behind the API key or a session. */
final class MetricsApi {
    static final String PATH = "/metrics";
    private static final String CONTENT_TYPE = "text/plain; version=0.0.4; charset=utf-8";
    private static final Logger LOG = LoggerFactory.getLogger(MetricsApi.class);

    private final ApiSupport api;

    MetricsApi(ApiSupport api) {
        this.api = api;
    }

    void handle(HttpExchange x, Metrics metrics) throws IOException {
        if (!api.authorised(x)) {
            return;
        }
        if (!"GET".equals(x.getRequestMethod())) {
            api.methodNotAllowed(x, "GET");
            return;
        }
        Metrics.Scrape scrape = metrics.scrape();
        if (!scrape.gaugeError().isEmpty()) {
            // Only the queue gauge is missing; the scrape still answers 200.
            LOG.warn("metrics gauge unavailable error={}", Delivery.redact(scrape.gaugeError()));
        }
        byte[] body = scrape.text().getBytes(StandardCharsets.UTF_8);
        x.getResponseHeaders().set("Content-Type", CONTENT_TYPE);
        x.sendResponseHeaders(200, body.length);
        try (OutputStream out = x.getResponseBody()) {
            out.write(body);
        }
    }
}
