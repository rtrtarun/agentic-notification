package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.Accounts;
import com.agentpulse.notification.application.FakeIdp;
import com.agentpulse.notification.application.Notify;
import com.agentpulse.notification.application.Oidc;
import com.agentpulse.notification.application.Pipeline;
import com.agentpulse.notification.application.PolicyEngine;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.RulesService;
import com.agentpulse.notification.infrastructure.Config;
import com.agentpulse.notification.infrastructure.InMemoryEventRepository;
import com.agentpulse.notification.infrastructure.MemoryAccountStore;
import com.agentpulse.notification.infrastructure.MemoryStores;
import com.agentpulse.notification.infrastructure.OidcHttp;
import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.time.Clock;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** A person signs in to the running service through a fake provider on the loopback interface. */
class SsoApiTest {
    private static final String CONSOLE = "http://console.test/";

    private final HttpClient client = HttpClient.newHttpClient();
    private final FakeIdp idp = new FakeIdp();
    private HttpServer provider;
    private HttpServer service;
    private String base;

    @BeforeEach
    void start() throws IOException {
        provider = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        idp.issuer = "http://127.0.0.1:" + provider.getAddress().getPort();
        provider.createContext("/", this::provide);
        provider.start();

        Config config = Config.load(Map.of("API_KEY", "key"));
        InMemoryEventRepository repository = new InMemoryEventRepository(Clock.systemUTC());
        NotificationProvider none = new NotificationProvider() {
            @Override public void send(Notification n) { }
            @Override public String name() { return "test"; }
        };
        PolicyEngine engine = new PolicyEngine(List.of());
        Accounts.Service accounts = new Accounts.Service(new MemoryAccountStore(), Duration.ofHours(1), Clock.systemUTC());
        Oidc oidc = Oidc.createForLoopbackTests(
                new Oidc.Settings("Contoso", idp.issuer, "client-1", "shh", "https://svc.test/api/auth/oidc/callback"),
                new OidcHttp(true), Clock.systemUTC());
        service = new HttpApi(config, new Pipeline(engine, none, repository), repository,
                new Notify.Service(config.notifyLimits(), none),
                new RulesService(new MemoryStores.Rules(), engine, List.of()), new MemoryStores.Deliveries(),
                Clock.systemUTC(), accounts)
                .withSingleSignOn(oidc, new Oidc.Policy("test-secret".getBytes(), CONSOLE, List.of("corp.com")))
                .start(0);
        base = "http://localhost:" + service.getAddress().getPort();
    }

    @AfterEach
    void stop() {
        service.stop(0);
        provider.stop(0);
    }

    private void provide(HttpExchange x) throws IOException {
        String url = idp.issuer + x.getRequestURI().getPath();
        var reply = "POST".equals(x.getRequestMethod())
                ? idp.postForm(url, Query.parse(new String(x.getRequestBody().readAllBytes(), StandardCharsets.UTF_8)))
                : idp.get(url);
        x.sendResponseHeaders(reply.status(), reply.body().length);
        x.getResponseBody().write(reply.body());
        x.close();
    }

    private HttpResponse<String> get(String path, String cookie) throws Exception {
        HttpRequest.Builder request = HttpRequest.newBuilder(URI.create(base + path));
        if (cookie != null) {
            request.header("Cookie", cookie);
        }
        return client.send(request.build(), HttpResponse.BodyHandlers.ofString());
    }

    private static String cookie(HttpResponse<String> response, String name) {
        return response.headers().allValues("Set-Cookie").stream()
                .filter(c -> c.startsWith(name + "=")).findFirst().orElse("");
    }

    private static String pair(String setCookie) {
        return setCookie.substring(0, setCookie.indexOf(';'));
    }

    /** Starts a sign-in and gives the callback's answer. */
    private HttpResponse<String> signIn() throws Exception {
        HttpResponse<String> start = get("/api/auth/oidc/start", null);
        assertEquals(302, start.statusCode());
        String location = start.headers().firstValue("Location").orElse("");
        assertTrue(location.startsWith(idp.issuer + "/authorize?"), location);
        Map<String, String> query = Query.parse(URI.create(location).getRawQuery());
        String tx = cookie(start, "attn_oidc");
        assertTrue(tx.endsWith("; Path=/api/auth/oidc; Max-Age=600; HttpOnly; SameSite=Lax"), tx);
        idp.claims.put("nonce", query.get("nonce"));
        return get("/api/auth/oidc/callback?code=abc&state=" + query.get("state"), pair(tx));
    }

    @Test
    void aPersonSignsInAndGetsASession() throws Exception {
        String status = get("/api/auth/status", null).body();
        assertTrue(status.contains("\"sso\":{\"enabled\":true,\"name\":\"Contoso\",\"startPath\":\"/api/auth/oidc/start\"}"),
                status);

        HttpResponse<String> callback = signIn();
        assertEquals(302, callback.statusCode());
        assertEquals(CONSOLE, callback.headers().firstValue("Location").orElse(""));
        assertTrue(cookie(callback, "attn_oidc").contains("Max-Age=0"), "the transaction cookie is cleared");
        String session = cookie(callback, "attn_session");
        assertTrue(session.contains("HttpOnly"), session);

        HttpResponse<String> me = get("/api/auth/me", pair(session));
        assertEquals(200, me.statusCode());
        assertTrue(me.body().contains("ann@corp.com") && me.body().contains("\"role\":\"member\""), me.body());
    }

    @Test
    void aRefusalRedirectsWithOneWordAndNoSession() throws Exception {
        idp.claims.put("email", "mallory@evil.com");
        HttpResponse<String> denied = signIn();
        assertEquals(CONSOLE + "?signin=denied", denied.headers().firstValue("Location").orElse(""));
        assertEquals("", cookie(denied, "attn_session"));

        idp.tokenStatus = 400;
        HttpResponse<String> failed = signIn();
        assertEquals(CONSOLE + "?signin=failed", failed.headers().firstValue("Location").orElse(""));
        assertEquals("", cookie(failed, "attn_session"));
    }

    @Test
    void anUnverifiedEmailIsDenied() throws Exception {
        idp.claims.put("email_verified", "true");
        HttpResponse<String> denied = signIn();
        assertEquals(CONSOLE + "?signin=denied", denied.headers().firstValue("Location").orElse(""));
        assertEquals("", cookie(denied, "attn_session"));
    }

    @Test
    void theFifthWaitingSignInGets503AtOnce() throws Exception {
        CountDownLatch release = new CountDownLatch(1);
        CountDownLatch asked = new CountDownLatch(1);
        provider.removeContext("/");
        provider.createContext("/", x -> {
            asked.countDown();
            try {
                release.await(10, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            provide(x);
        });
        List<CompletableFuture<HttpResponse<String>>> waiting = new ArrayList<>();
        for (int i = 0; i < 4; i++) {
            waiting.add(client.sendAsync(HttpRequest.newBuilder(URI.create(base + "/api/auth/oidc/start")).build(),
                    HttpResponse.BodyHandlers.ofString()));
        }
        assertTrue(asked.await(5, TimeUnit.SECONDS));
        // The four requests take their places in their own time; ask until the answer is the refusal.
        HttpResponse<String> busy;
        long deadline = System.nanoTime() + Duration.ofSeconds(5).toNanos();
        do {
            Thread.sleep(100);
            var next = client.sendAsync(HttpRequest.newBuilder(URI.create(base + "/api/auth/oidc/start")).build(),
                    HttpResponse.BodyHandlers.ofString());
            try {
                busy = next.get(500, TimeUnit.MILLISECONDS);
            } catch (TimeoutException e) {
                waiting.add(next);
                busy = null;
            }
        } while (busy == null && System.nanoTime() < deadline);
        release.countDown();

        assertTrue(busy != null, "a sign-in over the limit must not wait");
        assertEquals(503, busy.statusCode());
        assertEquals("5", busy.headers().firstValue("Retry-After").orElse(""));
        assertTrue(busy.body().contains("too many sign-ins wait for the identity provider"), busy.body());
        for (var one : waiting) {
            assertEquals(302, one.get(15, TimeUnit.SECONDS).statusCode());
        }
    }

    @Test
    void aProviderThatCannotBeReachedReturnsToTheConsole() throws Exception {
        idp.discoveryStatus = 500;
        HttpResponse<String> start = get("/api/auth/oidc/start", null);
        assertEquals(302, start.statusCode());
        assertEquals(CONSOLE + "?signin=failed", start.headers().firstValue("Location").orElse(""));
        assertEquals("", cookie(start, "attn_oidc"));
    }

    @Test
    void theConsoleAddressKeepsItsQueryAndFragment() {
        assertEquals("/", AuthApi.consoleAddress("", ""));
        assertEquals("/?signin=failed", AuthApi.consoleAddress("", "failed"));
        assertEquals("https://c/app?a=1&signin=denied&z=2#/in",
                AuthApi.consoleAddress("https://c/app?z=2&a=1#/in", "denied"));
    }
}
