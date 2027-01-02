package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.Accounts;
import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.RateLimiter;
import com.agentpulse.notification.infrastructure.Config;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpExchange;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.time.Clock;
import java.util.Map;
import java.util.Optional;

/** What every handler shares: the API-key check, size-limited body reading and JSON replies. */
final class ApiSupport {
    static final ObjectMapper JSON = new ObjectMapper().configure(DeserializationFeature.FAIL_ON_UNKNOWN_PROPERTIES, false);

    static final String SESSION_COOKIE = "attn_session";
    static final String CSRF_HEADER = "X-CSRF-Token";
    /** What Retry-After says while an event is being delivered; the same value as Go. */
    static final String RETRY_AFTER_SECONDS = "5";

    /** Who made a request: a service holding the API key, or a signed-in person with a session. */
    record Principal(boolean service, Accounts.User user, Accounts.Session session) {
        boolean admin() {
            return service || (user != null && Accounts.ROLE_ADMIN.equals(user.role()));
        }

        String actor() {
            return service ? "api-key" : user.email();
        }
    }

    /** The route groups. Each group has its own bucket for each caller, so a flood on one cannot use up another. */
    static final String GROUP_WEBHOOK = "webhook";
    static final String GROUP_EVENTS = "events";
    static final String GROUP_NOTIFY = "notify";
    static final String GROUP_MCP = "mcp";
    static final String GROUP_TRACES = "traces";
    /** The answer to a caller that used up its bucket. It is the same text as in Go. */
    static final String RATE_LIMITED = "rate limit exceeded";

    private static final Logger LOG = LoggerFactory.getLogger(ApiSupport.class);

    private final Config config;
    private volatile Accounts.Service accounts;
    private volatile RateLimiter limiter;

    ApiSupport(Config config) {
        this.config = config;
        this.limiter = config.rateLimitPerMinute() > 0 ? new RateLimiter(config.rateLimitPerMinute(), Clock.systemUTC()) : null;
    }

    /** Uses {@code clock} for the inbound rate limits. With RATE_LIMIT_PER_MINUTE=0 there is no limit. */
    ApiSupport withClock(Clock clock) {
        this.limiter = config.rateLimitPerMinute() > 0 ? new RateLimiter(config.rateLimitPerMinute(), clock) : null;
        return this;
    }

    /** Lets signed-in people use the protected endpoints. Without it only the API key works. */
    ApiSupport withAccounts(Accounts.Service accounts) {
        this.accounts = accounts;
        return this;
    }

    /** SameSite for the session cookie, as written in the header. */
    String sameSite() {
        return switch (config.authCookieSameSite()) {
            case "strict" -> "Strict";
            case "none" -> "None";
            default -> "Lax";
        };
    }

    /** Whether the session cookie is marked Secure. SameSite=None always needs it. */
    boolean secureCookie(HttpExchange x) {
        if ("none".equals(config.authCookieSameSite())) {
            return true;
        }
        return switch (config.authCookieSecure()) {
            case "true" -> true;
            case "false" -> false;
            default -> "https".equalsIgnoreCase(x.getRequestHeaders().getFirst("X-Forwarded-Proto"));
        };
    }

    /**
     * Gives the address of the person or program that sent the request. Usually, this is the address of the
     * connection. If that address is in TRUSTED_PROXY, X-Forwarded-For can name a different address. Without a
     * trusted proxy, all people behind a proxy have the address of the proxy.
     */
    String clientAddress(HttpExchange x) {
        InetSocketAddress a = x.getRemoteAddress();
        if (a == null || a.getAddress() == null) {
            return "unknown";
        }
        return resolve(x, a.getAddress().getHostAddress()).address();
    }

    /**
     * Gives the address for a log line. This is the address of the connection, or the client address from a trusted
     * proxy.
     */
    String remoteForLog(HttpExchange x) {
        InetSocketAddress a = x.getRemoteAddress();
        if (a != null && a.getAddress() != null) {
            ClientAddress.Resolved client = resolve(x, a.getAddress().getHostAddress());
            if (client.forwarded()) {
                return client.address();
            }
        }
        return String.valueOf(a);
    }

    private ClientAddress.Resolved resolve(HttpExchange x, String peer) {
        return ClientAddress.resolve(peer, x.getRequestHeaders().get("X-Forwarded-For"), config.trustedProxies());
    }

    /** The session cookie's value, or empty. */
    String sessionToken(HttpExchange x) {
        return cookie(x, SESSION_COOKIE);
    }

    /** The value of the first cookie with this name, or empty. */
    String cookie(HttpExchange x, String name) {
        java.util.List<String> headers = x.getRequestHeaders().get("Cookie");
        if (headers != null) {
            for (String header : headers) {
                for (String part : header.split(";")) {
                    String p = part.trim();
                    if (p.startsWith(name + "=")) {
                        return p.substring(name.length() + 1);
                    }
                }
            }
        }
        return "";
    }

    private static boolean unsafeMethod(String method) {
        return !method.equals("GET") && !method.equals("HEAD") && !method.equals("OPTIONS");
    }

    /**
     * Works out who is calling. The API key works as before; otherwise a valid session cookie works, and a
     * cookie that changes anything must also carry the session's CSRF token. Answers 401, 403 or 503 itself and
     * returns null when the request may not continue.
     */
    Principal authenticate(HttpExchange x) throws IOException {
        // As in Go: a key is compared only when one is configured; otherwise a session may still sign the caller in.
        boolean hasKey = !apiKeyFrom(x).isEmpty() && !config.apiKey().isEmpty();
        if (!hasKey && accounts != null) {
            String token = sessionToken(x);
            if (!token.isEmpty()) {
                Optional<Accounts.Authenticated> who = accounts.authenticate(token);
                if (who.isEmpty()) {
                    error(x, 401, "missing or invalid api key");
                    return null;
                }
                String csrf = x.getRequestHeaders().getFirst(CSRF_HEADER);
                if (unsafeMethod(x.getRequestMethod()) && (csrf == null || !sameSecret(who.get().session().csrf(), csrf))) {
                    error(x, 403, "missing or invalid csrf token");
                    return null;
                }
                return new Principal(false, who.get().user(), who.get().session());
            }
        }
        return authorisedByKey(x) ? new Principal(true, null, null) : null;
    }

    /**
     * Takes one token of the bucket of {@code group} for the caller {@code who}. Call it after authentication. On
     * the agent routes, the body is not read yet. The webhook reads the body for the signature check first, and
     * then it calls this method. The limiter itself never looks at the body, so it cannot treat a critical event
     * differently. When the bucket is empty, it answers 429 with {@code Retry-After} and returns false. The
     * service did not process the request: the sender sends it again. A webhook has no principal: its signature
     * was checked before. Pass null.
     */
    boolean allowed(HttpExchange x, Principal who, String group) throws IOException {
        RateLimiter current = limiter;
        if (current == null) {
            return true;
        }
        String kind = kind(group, who);
        RateLimiter.Result res = current.allow(group + "|" + (who != null && !who.service() ? "user:" + who.user().id() : kind));
        if (res.allowed()) {
            return true;
        }
        if (res.report()) {
            LOG.info("request rate limited route={} principal_kind={}", group, kind);
        }
        x.getResponseHeaders().set("Retry-After", Long.toString(res.retryAfterSeconds()));
        error(x, 429, RATE_LIMITED);
        return false;
    }

    /** The kind of the caller. It is the only part of a caller that is logged. */
    private String kind(String group, Principal who) {
        if (GROUP_WEBHOOK.equals(group) || who == null) {
            return "github";
        }
        if (!who.service()) {
            return "user";
        }
        return config.apiKey().isEmpty() ? "anonymous" : "service";
    }

    /** Like {@link #authorised} but also requires an admin: the API key, or a signed-in admin. */
    boolean authorisedAdmin(HttpExchange x) throws IOException {
        Principal p = authenticate(x);
        if (p == null) {
            return false;
        }
        if (!p.admin()) {
            error(x, 403, "admin access required");
            return false;
        }
        return true;
    }

    Config config() {
        return config;
    }

    /** Whether the caller may use a protected endpoint: the API key or a signed-in person. Answers itself when not. */
    boolean authorised(HttpExchange x) throws IOException {
        return authenticate(x) != null;
    }

    /**
     * The API key a request carries: {@code X-API-Key}, or else a Bearer token in {@code Authorization}, as in Go.
     * Empty when it carries neither.
     */
    static String apiKeyFrom(HttpExchange x) {
        String key = x.getRequestHeaders().getFirst("X-API-Key");
        if (key != null && !key.isEmpty()) {
            return key;
        }
        String authorization = x.getRequestHeaders().getFirst("Authorization");
        if (authorization == null) {
            return "";
        }
        int space = authorization.indexOf(' ');
        if (space < 0 || !authorization.substring(0, space).equalsIgnoreCase("Bearer")) {
            return "";
        }
        return authorization.substring(space + 1).trim();
    }

    /** The API key check. Answers 401 or 503 itself and returns false when the request may not continue. */
    private boolean authorisedByKey(HttpExchange x) throws IOException {
        String key = apiKeyFrom(x);
        String want = config.apiKey();
        if (!key.isEmpty() && !want.isEmpty()) {
            if (sameSecret(want, key)) {
                return true;
            }
            error(x, 401, "missing or invalid api key");
            return false;
        }
        if (want.isEmpty()) {
            if (config.allowUnauthenticated()) {
                return true;
            }
            error(x, 503, "api key not configured");
            return false;
        }
        error(x, 401, "missing or invalid api key");
        return false;
    }

    /** Compares in constant time. Hashing first gives both sides one length, so the length does not leak. */
    static boolean sameSecret(String want, String got) {
        try {
            MessageDigest sha = MessageDigest.getInstance("SHA-256");
            return MessageDigest.isEqual(sha.digest(want.getBytes(StandardCharsets.UTF_8)),
                    sha.digest(got.getBytes(StandardCharsets.UTF_8)));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    /** Reads the body up to the configured limit; answers 413 or 400 itself and returns null when it cannot. */
    byte[] readBody(HttpExchange x) throws IOException {
        long limit = config.maxBodyBytes() > 0 ? config.maxBodyBytes() : Config.DEFAULT_MAX_BODY_BYTES;
        try (InputStream in = x.getRequestBody()) {
            byte[] body = in.readNBytes((int) limit + 1);
            if (body.length > limit) {
                error(x, 413, "request body too large");
                return null;
            }
            return body;
        } catch (IOException e) {
            error(x, 400, "unreadable request body");
            return null;
        }
    }

    /** Reads a size-limited JSON body. Answers 413 or 400 itself and returns empty when it cannot. */
    Optional<JsonNode> readJson(HttpExchange x) throws IOException {
        byte[] body = readBody(x);
        if (body == null) {
            return Optional.empty();
        }
        try {
            JsonNode node = JSON.readTree(body);
            if (node == null || node.isMissingNode()) {
                error(x, 400, "invalid request payload");
                return Optional.empty();
            }
            return Optional.of(node);
        } catch (IOException e) {
            error(x, 400, "invalid request payload");
            return Optional.empty();
        }
    }

    /** Answers 405 with an Allow header. */
    void methodNotAllowed(HttpExchange x, String allow) throws IOException {
        x.getResponseHeaders().set("Allow", allow);
        error(x, 405, "method not allowed");
    }

    /** Asks the sender to retry an event another request is sending: it may not have been delivered yet. */
    void deliveryInProgress(HttpExchange x, Pipeline.DeliveryInProgressException e) throws IOException {
        x.getResponseHeaders().set("Retry-After", RETRY_AFTER_SECONDS);
        error(x, 503, e.getMessage());
    }

    void error(HttpExchange x, int status, String message) throws IOException {
        reply(x, status, Map.of("error", message));
    }

    void reply(HttpExchange x, int status, Object body) throws IOException {
        byte[] bytes;
        try {
            bytes = JSON.writeValueAsBytes(body);
        } catch (JsonProcessingException e) {
            bytes = "{\"error\":\"internal error\"}".getBytes(StandardCharsets.UTF_8);
            status = 500;
        }
        x.getResponseHeaders().set("Content-Type", "application/json");
        x.sendResponseHeaders(status, bytes.length);
        try (OutputStream out = x.getResponseBody()) {
            out.write(bytes);
        }
    }

    /** An empty reply, such as 204. */
    void replyEmpty(HttpExchange x, int status) throws IOException {
        x.sendResponseHeaders(status, -1);
    }
}
