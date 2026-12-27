package com.agentpulse.notification.interfaces;

import java.util.Set;

/**
 * Low-cardinality route labels, ported from the Go service's {@code routeLabel} with the same list, so a request's
 * span has the same name in both services ({@code "<method> <route>"}). Ids in a path never become a label.
 */
final class Routes {
    static final String INBOX_PREFIX = "/api/notifications";
    static final String OTHER = "other";
    /** Go's {@code knownRoutes}, including routes only the Go service serves, so labels stay identical. */
    static final Set<String> KNOWN = Set.of("/notify", "/health", "/healthz", "/metrics", "/webhooks/github", "/feedback",
            "/events", "/v1/tenants", "/v1/rules", "/v1/notify", "/v1/feedback", "/v1/learning", "/v1/analytics",
            "/docs", "/openapi.json",
            INBOX_PREFIX, "/api/analytics", "/api/activity", "/api/rules", "/api/policies", "/api/channels",
            "/api/deliveries", "/api/auth", "/api/users", "/api/audit", "/api/overrides", "/api/digests", "/api/explain",
            "/api/attention", "/api/learning", "/api/events", "/api/mcp", "/api/traces", "/api/me", "/api/integrations",
            "/api/preferences", "/api/stream");

    /** Go's action links hold a secret token in the path; this is the only name they ever have. */
    private static final String ACTIONS_PREFIX = "/v1/actions/";

    private Routes() {}

    /** The label for a path: itself when known, its {@code /api/} collection, or {@code other}. */
    static String label(String path) {
        if (path.startsWith(ACTIONS_PREFIX)) {
            return ACTIONS_PREFIX + "{token}";
        }
        if (path.equals(INBOX_PREFIX) || path.startsWith(INBOX_PREFIX + "/")) {
            return INBOX_PREFIX;
        }
        if (KNOWN.contains(path)) {
            return path;
        }
        if (path.startsWith("/docs/")) {
            return "/docs";
        }
        // Ids (and /v1 tenant and user ids) are unbounded, so a path collapses to its collection.
        for (String root : new String[] {"/v1/", "/api/"}) {
            if (path.startsWith(root)) {
                int slash = path.indexOf('/', root.length());
                String collection = slash < 0 ? path : path.substring(0, slash);
                if (KNOWN.contains(collection)) {
                    return collection;
                }
            }
        }
        return OTHER;
    }

    /**
     * The path written to the log. A {@code /v1/} path carries tenant ids, user ids and action tokens, so it is
     * logged as its route label, as in Go.
     */
    static String logPath(String path) {
        return path.startsWith("/v1/") ? label(path) : path;
    }

    /** The route a request's server span is named after, or null for the health checks, which are not traced. */
    static String traced(String path) {
        return path.equals("/health") || path.equals("/healthz") ? null : label(path);
    }
}
