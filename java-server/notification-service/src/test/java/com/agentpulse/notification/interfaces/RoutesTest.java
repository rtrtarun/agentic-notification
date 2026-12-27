package com.agentpulse.notification.interfaces;

import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;

/** The cases of the Go service's route label tests, so both services give one request one label. */
class RoutesTest {
    @Test
    void labelsAreGoLabels() {
        String[][] cases = {
                {"/notify", "/notify"}, {"/metrics", "/metrics"}, {"/health", "/health"}, {"/healthz", "/healthz"},
                {"/api/rules/abc", "/api/rules"}, {"/api/analytics", "/api/analytics"}, {"/api/unknown/thing", "other"},
                {"/api/notifications", "/api/notifications"}, {"/api/notifications/abc/snooze", "/api/notifications"},
                {"/v1/tenants/acme/users/u1/contact", "/v1/tenants"}, {"/v1/rules/7", "/v1/rules"},
                {"/v1/notify", "/v1/notify"}, {"/v1/unknown/x", "other"}, {"/v1/actions", "other"},
                {"/v1/actions/abc", "/v1/actions/{token}"}, {"/v1/actions/", "/v1/actions/{token}"},
                {"/v1/actions/a/b", "/v1/actions/{token}"}, {"/docs/index.html", "/docs"},
                {"/openapi.json", "/openapi.json"}, {"/random/scanner/path", "other"},
        };
        for (String[] c : cases) {
            assertEquals(c[1], Routes.label(c[0]), c[0]);
        }
    }

    @Test
    void healthChecksAreNotTraced() {
        assertNull(Routes.traced("/health"));
        assertNull(Routes.traced("/healthz"));
    }

    @Test
    void theLogNeverHoldsAV1Path() {
        assertEquals("/v1/actions/{token}", Routes.logPath("/v1/actions/secret-token"));
        assertEquals("/v1/tenants", Routes.logPath("/v1/tenants/acme/users/a@b.com/contact"));
        assertEquals("/api/rules/abc", Routes.logPath("/api/rules/abc"));
    }
}
