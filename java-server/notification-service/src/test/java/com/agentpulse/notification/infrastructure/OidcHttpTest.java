package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Oidc;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.Executors;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

/** The requests to the identity provider: https only, no redirects, a time limit and a size limit. */
class OidcHttpTest {
    private HttpServer server;
    private String base;

    @BeforeEach
    void start() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/echo", x -> {
            byte[] body = x.getRequestBody().readAllBytes();
            x.sendResponseHeaders(200, body.length == 0 ? -1 : body.length);
            x.getResponseBody().write(body);
            x.close();
        });
        server.createContext("/moved", x -> {
            x.getResponseHeaders().set("Location", "/echo");
            x.sendResponseHeaders(302, -1);
            x.close();
        });
        server.createContext("/big", x -> {
            x.sendResponseHeaders(200, OidcHttp.MAX_BODY + 100);
            x.getResponseBody().write(new byte[OidcHttp.MAX_BODY + 100]);
            x.close();
        });
        server.createContext("/stalled", x -> {
            x.sendResponseHeaders(200, 0); // headers, and then no body
            x.getResponseBody().flush();
        });
        server.setExecutor(Executors.newCachedThreadPool());
        server.start();
        base = "http://127.0.0.1:" + server.getAddress().getPort();
    }

    @AfterEach
    void stop() {
        server.stop(0);
    }

    @Test
    void aFormIsPostedEncodedAndARedirectIsNotFollowed() throws IOException {
        OidcHttp http = new OidcHttp(true);
        Map<String, String> form = new LinkedHashMap<>();
        form.put("code", "a b&c");
        form.put("grant_type", "authorization_code");
        assertEquals("code=a+b%26c&grant_type=authorization_code",
                new String(http.postForm(base + "/echo", form).body(), StandardCharsets.UTF_8));
        assertEquals(302, http.get(base + "/moved").status());
    }

    @Test
    void aBodyIsCutAtTheLimitAndAStalledBodyTimesOut() throws IOException {
        assertEquals(OidcHttp.MAX_BODY, new OidcHttp(true).get(base + "/big").body().length);
        Oidc.Http quick = new OidcHttp(true, Duration.ofMillis(300));
        assertThrows(IOException.class, () -> quick.get(base + "/stalled"));
    }

    @Test
    void outsideTestsOnlyHttpsIsAccepted() {
        assertThrows(IOException.class, () -> new OidcHttp(false).get(base + "/echo"));
        assertThrows(IOException.class, () -> new OidcHttp(true).get("http://example.invalid/x"));
        assertThrows(IOException.class, () -> new OidcHttp(true).get("http://127.0.0.1:1/x"));
    }
}
