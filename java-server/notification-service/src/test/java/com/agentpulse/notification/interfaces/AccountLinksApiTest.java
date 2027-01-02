package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.Accounts;
import com.agentpulse.notification.application.MailSender;
import com.agentpulse.notification.application.Notify;
import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports.EventRepository;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.RulesService;
import com.agentpulse.notification.domain.Rule;
import com.agentpulse.notification.infrastructure.Config;
import com.agentpulse.notification.infrastructure.InMemoryEventRepository;
import com.agentpulse.notification.infrastructure.MemoryAccountStore;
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
import java.util.List;
import java.util.Map;
import java.util.concurrent.BlockingQueue;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The password reset and email verification endpoints (milestone 47b), with the answers the Go service gives. */
class AccountLinksApiTest {
    private static final ObjectMapper JSON = new ObjectMapper();
    private static final String PASSWORD = "correct horse battery";
    private static final String NEW_PASSWORD = "a brand new password";
    private static final Map<String, String> KEY = Map.of("X-API-Key", "k");
    private static final NotificationProvider OK = new NotificationProvider() {
        @Override public void send(Notification n) { }
        @Override public String name() { return "ok"; }
    };

    private final HttpClient client = HttpClient.newHttpClient();
    private final BlockingQueue<String> mails = new LinkedBlockingQueue<>();
    private HttpServer server;
    private MailSender sender;
    private String base;

    @AfterEach
    void stop() {
        if (server != null) {
            server.stop(0);
        }
        if (sender != null) {
            sender.close();
        }
    }

    /** {@code mail} false leaves the features off, as without an email provider or a console address. */
    private void start(boolean mail, boolean requireVerification) throws Exception {
        start(mail, requireVerification, new MemoryAccountStore());
    }

    private void start(boolean mail, boolean requireVerification, Accounts.Store store) throws Exception {
        Config config = Config.load(Map.of("API_KEY", "k", "ALLOW_UNSIGNED_WEBHOOKS", "true"));
        EventRepository repo = new InMemoryEventRepository(Clock.systemUTC());
        PolicyEngine engine = new PolicyEngine(List.of());
        RulesService rules = new RulesService(new MemoryStores.Rules(), engine, List.of(new Rule("", "default", "",
                new Rule.Condition("github", "", ""), new Rule.Outcome("standard", "default routing", false), false, false)));
        Accounts.Service accounts = new Accounts.Service(store, Duration.ofHours(1), Clock.systemUTC())
                .withSignup(true);
        if (mail) {
            sender = new MailSender((to, subject, text) -> mails.add(to + "\n" + text));
            accounts.withAccountMail(sender, "https://console.test", requireVerification);
        }
        accounts.bootstrap("admin@corp.test", PASSWORD);
        server = new HttpApi(config, new Pipeline(engine, OK, repo), repo, new Notify.Service(config.notifyLimits(), OK), rules,
                new MemoryStores.Deliveries(), Clock.systemUTC(), accounts).start(0);
        base = "http://localhost:" + server.getAddress().getPort();
    }

    private HttpResponse<String> post(String path, String body, Map<String, String> headers) throws Exception {
        HttpRequest.Builder b = HttpRequest.newBuilder(URI.create(base + path)).POST(HttpRequest.BodyPublishers.ofString(body));
        headers.forEach(b::header);
        return client.send(b.build(), HttpResponse.BodyHandlers.ofString());
    }

    private HttpResponse<String> get(String path, Map<String, String> headers) throws Exception {
        HttpRequest.Builder b = HttpRequest.newBuilder(URI.create(base + path)).GET();
        headers.forEach(b::header);
        return client.send(b.build(), HttpResponse.BodyHandlers.ofString());
    }

    private static JsonNode json(HttpResponse<String> r) throws Exception {
        return JSON.readTree(r.body());
    }

    private String nextToken() throws Exception {
        String mail = mails.poll(5, TimeUnit.SECONDS);
        assertTrue(mail != null, "no mail arrived");
        int at = mail.indexOf("?token=") + "?token=".length();
        int end = mail.indexOf('\n', at);
        return mail.substring(at, end < 0 ? mail.length() : end).trim();
    }

    @Test
    void withoutMailTheStatusSaysOffAndEveryEndpointAnswers503() throws Exception {
        start(false, false);
        JsonNode status = json(get("/api/auth/status", Map.of()));
        assertFalse(status.get("passwordReset").asBoolean());
        assertEquals("off", status.get("emailVerification").asText());
        for (String path : List.of("/api/auth/password-reset", "/api/auth/password-reset/confirm")) {
            HttpResponse<String> r = post(path, "{\"email\":\"a@b.test\",\"token\":\"x\",\"password\":\"" + NEW_PASSWORD + "\"}", Map.of());
            assertEquals(503, r.statusCode(), path);
            assertEquals("password reset is not configured", json(r).get("error").asText());
        }
        for (String path : List.of("/api/auth/verify-email", "/api/auth/verify-email/resend")) {
            HttpResponse<String> r = post(path, "{\"email\":\"a@b.test\",\"token\":\"x\"}", Map.of());
            assertEquals(503, r.statusCode(), path);
            assertEquals("email verification is off", json(r).get("error").asText());
        }
    }

    @Test
    void resetWithoutVerificationKeepsVerificationOff() throws Exception {
        start(true, false);
        JsonNode status = json(get("/api/auth/status", Map.of()));
        assertTrue(status.get("passwordReset").asBoolean());
        assertEquals("off", status.get("emailVerification").asText());
        assertEquals(503, post("/api/auth/verify-email", "{\"token\":\"x\"}", Map.of()).statusCode());
        HttpResponse<String> signup = post("/api/auth/signup", "{\"email\":\"n@corp.test\",\"name\":\"N\",\"password\":\"" + PASSWORD + "\"}", Map.of());
        assertEquals("your request was received; an admin must approve it before you can sign in", json(signup).get("message").asText());
    }

    @Test
    void theRefusalsAndTheWrongMethodMatchTheContract() throws Exception {
        start(true, true);
        assertEquals(405, get("/api/auth/password-reset", Map.of()).statusCode());
        assertEquals(405, get("/api/auth/password-reset/confirm", Map.of()).statusCode());
        assertEquals(405, get("/api/auth/verify-email", Map.of()).statusCode());
        assertEquals(405, get("/api/auth/verify-email/resend", Map.of()).statusCode());
        assertEquals(400, post("/api/auth/password-reset", "{}", Map.of()).statusCode());
        assertEquals(400, post("/api/auth/password-reset", "{\"email\":\"  \"}", Map.of()).statusCode());
        assertEquals(400, post("/api/auth/password-reset", "{", Map.of()).statusCode());
        assertEquals(400, post("/api/auth/verify-email/resend", "{}", Map.of()).statusCode());

        HttpResponse<String> unknown = post("/api/auth/password-reset/confirm",
                "{\"token\":\"unknown\",\"password\":\"" + NEW_PASSWORD + "\"}", Map.of());
        assertEquals(400, unknown.statusCode());
        assertEquals("this link is invalid or has expired", json(unknown).get("error").asText());
        HttpResponse<String> weak = post("/api/auth/password-reset/confirm", "{\"token\":\"unknown\",\"password\":\"short\"}", Map.of());
        assertEquals(400, weak.statusCode());
        assertTrue(json(weak).has("error"));
        HttpResponse<String> verify = post("/api/auth/verify-email", "{\"token\":\"unknown\"}", Map.of());
        assertEquals(400, verify.statusCode());
        assertEquals("this link is invalid or has expired", json(verify).get("error").asText());
    }

    @Test
    void everyEmailGetsTheSameAnswer() throws Exception {
        start(true, true);
        HttpResponse<String> known = post("/api/auth/password-reset", "{\"email\":\"admin@corp.test\"}", Map.of());
        HttpResponse<String> unknown = post("/api/auth/password-reset", "{\"email\":\"nobody@corp.test\"}", Map.of());
        assertEquals(202, known.statusCode());
        assertEquals(known.statusCode(), unknown.statusCode());
        assertEquals(known.body(), unknown.body());
        assertEquals("requested", json(known).get("status").asText());
        HttpResponse<String> resend = post("/api/auth/verify-email/resend", "{\"email\":\"nobody@corp.test\"}", Map.of());
        assertEquals(202, resend.statusCode());
        assertEquals(known.body(), resend.body());
    }

    @Test
    void theRequestsAboveTheLimitGet429WithRetryAfter() throws Exception {
        start(true, false);
        for (int i = 0; i < 20; i++) {
            assertEquals(202, post("/api/auth/password-reset", "{\"email\":\"nobody@corp.test\"}", Map.of()).statusCode());
        }
        HttpResponse<String> limited = post("/api/auth/password-reset", "{\"email\":\"nobody@corp.test\"}", Map.of());
        assertEquals(429, limited.statusCode());
        assertEquals("3600", limited.headers().firstValue("Retry-After").orElse(""));
    }

    @Test
    void aFullResetThroughHttp() throws Exception {
        start(true, false);
        HttpResponse<String> login = post("/api/auth/login", "{\"email\":\"admin@corp.test\",\"password\":\"" + PASSWORD + "\"}", Map.of());
        String cookie = login.headers().firstValue("Set-Cookie").orElseThrow().split(";")[0];
        assertEquals(200, get("/api/auth/me", Map.of("Cookie", cookie)).statusCode());

        assertEquals(202, post("/api/auth/password-reset", "{\"email\":\"admin@corp.test\"}", Map.of()).statusCode());
        String token = nextToken();
        HttpResponse<String> done = post("/api/auth/password-reset/confirm",
                "{\"token\":\"" + token + "\",\"password\":\"" + NEW_PASSWORD + "\"}", Map.of());
        assertEquals(204, done.statusCode());
        assertEquals("", done.body());
        assertEquals(401, get("/api/auth/me", Map.of("Cookie", cookie)).statusCode(), "the old session ended");
        assertEquals(400, post("/api/auth/password-reset/confirm",
                "{\"token\":\"" + token + "\",\"password\":\"" + NEW_PASSWORD + "\"}", Map.of()).statusCode(), "a second use");
        assertEquals(401, post("/api/auth/login", "{\"email\":\"admin@corp.test\",\"password\":\"" + PASSWORD + "\"}", Map.of()).statusCode());
        assertEquals(200, post("/api/auth/login", "{\"email\":\"admin@corp.test\",\"password\":\"" + NEW_PASSWORD + "\"}", Map.of()).statusCode());
    }

    @Test
    void aFullVerificationThroughHttpAndTheUnverifiedSignIn() throws Exception {
        start(true, true);
        assertEquals("required", json(get("/api/auth/status", Map.of())).get("emailVerification").asText());
        HttpResponse<String> signup = post("/api/auth/signup",
                "{\"email\":\"new@corp.test\",\"name\":\"New\",\"password\":\"" + PASSWORD + "\"}", Map.of());
        assertEquals(202, signup.statusCode());
        assertEquals("your request was received; check your email to verify your address, then an admin must approve it before you can sign in",
                json(signup).get("message").asText());

        HttpResponse<String> denied = post("/api/auth/login", "{\"email\":\"new@corp.test\",\"password\":\"" + PASSWORD + "\"}", Map.of());
        assertEquals(403, denied.statusCode());
        assertEquals("unverified", json(denied).get("code").asText());
        assertFalse(json(denied).has("csrfToken"));
        assertEquals(401, post("/api/auth/login", "{\"email\":\"new@corp.test\",\"password\":\"wrong password here\"}", Map.of()).statusCode(),
                "a wrong password stays generic");

        JsonNode before = json(get("/api/users", KEY)).get("users");
        assertEquals(List.of(true, false), List.of(before.get(0).get("emailVerified").asBoolean(), before.get(1).get("emailVerified").asBoolean()));

        assertEquals(204, post("/api/auth/verify-email", "{\"token\":\"" + nextToken() + "\"}", Map.of()).statusCode());
        assertTrue(json(get("/api/users", KEY)).get("users").get(1).get("emailVerified").asBoolean());
        assertEquals("pending", json(post("/api/auth/login", "{\"email\":\"new@corp.test\",\"password\":\"" + PASSWORD + "\"}", Map.of())).get("code").asText());
    }

    @Test
    void theApiKeyPrincipalIsVerifiedAndASignInShowsTheField() throws Exception {
        start(true, true);
        assertTrue(json(get("/api/auth/me", KEY)).get("user").get("emailVerified").asBoolean());
        JsonNode login = json(post("/api/auth/login", "{\"email\":\"admin@corp.test\",\"password\":\"" + PASSWORD + "\"}", Map.of()));
        assertTrue(login.get("user").get("emailVerified").asBoolean());
    }

    /** Milestone 47b: with verification required, the API key path and /notify work as before. */
    @Test
    void notifyStillWorksWhenVerificationRequired() throws Exception {
        start(true, true);
        post("/api/auth/signup", "{\"email\":\"new@corp.test\",\"name\":\"New\",\"password\":\"" + PASSWORD + "\"}", Map.of());
        assertEquals(403, post("/api/auth/login", "{\"email\":\"new@corp.test\",\"password\":\"" + PASSWORD + "\"}", Map.of()).statusCode());
        HttpResponse<String> notify = post("/notify",
                "{\"agent\":{\"name\":\"bot\"},\"title\":\"Payment failed\",\"message\":\"critical alert\"}",
                Map.of("X-API-Key", "k", "Content-Type", "application/json"));
        assertEquals(202, notify.statusCode(), notify.body());
    }

    /** A database error can quote the hash of a token, so the log holds the class of the error only. */
    @Test
    void aFailedTokenUseLogsOnlyTheClassOfTheError() throws Exception {
        Accounts.Store broken = (Accounts.Store) java.lang.reflect.Proxy.newProxyInstance(
                Accounts.Store.class.getClassLoader(), new Class<?>[] {Accounts.Store.class}, (proxy, method, args) -> {
                    if (method.getName().equals("consumeToken")) {
                        throw new com.agentpulse.notification.application.Ports.PortException(
                                "duplicate key value violates constraint: token_hash=SECRETHASH", null);
                    }
                    try {
                        return method.invoke(new MemoryAccountStore(), args);
                    } catch (java.lang.reflect.InvocationTargetException e) {
                        throw e.getCause();
                    }
                });
        ch.qos.logback.classic.Logger root = (ch.qos.logback.classic.Logger) org.slf4j.LoggerFactory.getLogger(org.slf4j.Logger.ROOT_LOGGER_NAME);
        ch.qos.logback.core.read.ListAppender<ch.qos.logback.classic.spi.ILoggingEvent> logs = new ch.qos.logback.core.read.ListAppender<>();
        logs.start();
        root.addAppender(logs);
        try {
            start(true, true, broken);
            HttpResponse<String> r = post("/api/auth/verify-email", "{\"token\":\"some-token\"}", Map.of());
            assertEquals(500, r.statusCode());
            assertEquals("internal error", json(r).get("error").asText());
            String all = logs.list.stream().map(e -> e.getFormattedMessage()).reduce("", (a, b) -> a + "\n" + b);
            assertTrue(all.contains("account link request failed error=PortException"), all);
            assertFalse(all.contains("SECRETHASH") || all.contains("some-token"), all);
        } finally {
            root.detachAppender(logs);
        }
    }
}
