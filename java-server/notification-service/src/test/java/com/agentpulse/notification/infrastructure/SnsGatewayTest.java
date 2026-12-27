package com.agentpulse.notification.infrastructure;

import ch.qos.logback.classic.Level;
import ch.qos.logback.classic.Logger;
import ch.qos.logback.classic.spi.ILoggingEvent;
import ch.qos.logback.core.read.ListAppender;
import com.agentpulse.notification.Main;
import com.agentpulse.notification.application.Delivery;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Targets;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpHandler;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.slf4j.LoggerFactory;

import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneId;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTimeoutPreemptively;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The Amazon SNS gateway against the fixture shared with the Go service. */
class SnsGatewayTest {
    private final List<HttpServer> servers = new ArrayList<>();

    private record Seen(String method, String path, Map<String, String> headers, String body) {}

    @AfterEach
    void stop() {
        servers.forEach(s -> s.stop(0));
    }

    private static JsonNode fixture() throws IOException {
        return new ObjectMapper().readTree(Files.readString(Path.of("../../docs/contract/providers/sns-publish.json")));
    }

    private static String str(JsonNode node, String field) {
        return node.get(field).asText();
    }

    private static Config.Aws aws(JsonNode f, String sessionToken) {
        return new Config.Aws(str(f, "region"), str(f, "accessKeyId"), str(f, "secretAccessKey"), sessionToken);
    }

    /** A clock in a zone far from UTC: the signature must not follow it. */
    private static Clock clock(JsonNode f) {
        return Clock.fixed(Instant.parse(str(f, "clock")), ZoneId.of("Pacific/Kiritimati"));
    }

    private URI server(int status, List<Seen> seen) throws IOException {
        HttpServer s = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        s.createContext("/", ex -> {
            Map<String, String> headers = new java.util.TreeMap<>(String.CASE_INSENSITIVE_ORDER);
            ex.getRequestHeaders().forEach((k, v) -> headers.put(k, String.join(",", v)));
            seen.add(new Seen(ex.getRequestMethod(), ex.getRequestURI().getRawPath(), headers,
                    new String(ex.getRequestBody().readAllBytes(), StandardCharsets.UTF_8)));
            ex.getResponseHeaders().add("Location", "/elsewhere");
            ex.sendResponseHeaders(status, -1);
            ex.close();
        });
        s.start();
        servers.add(s);
        return URI.create("http://127.0.0.1:" + s.getAddress().getPort() + "/");
    }

    @Test
    void theSignerMatchesTheAwsVector() throws Exception {
        JsonNode v = fixture().get("sigv4Vector");
        SmsGateways.SigV4 signed = SmsGateways.sign(str(v, "method"), URI.create(str(v, "url")), null,
                str(v, "body").getBytes(StandardCharsets.UTF_8), str(v, "service"),
                new Config.Aws(str(v, "region"), str(v, "accessKeyId"), str(v, "secretAccessKey"), ""),
                Instant.parse(str(v, "clock")));
        assertEquals(str(v, "canonicalRequest"), signed.canonicalRequest());
        assertEquals(str(v, "stringToSign"), signed.stringToSign());
        assertEquals(str(v, "signature"), signed.signature());
        assertEquals(str(v, "authorization"), signed.headers().get("Authorization"));
        assertEquals("SigV4[]", signed.toString());
    }

    @Test
    void everyCaseOfTheSharedFixtureIsSentByteForByte() throws Exception {
        JsonNode f = fixture();
        for (JsonNode c : f.get("cases")) {
            String name = str(c, "name");
            JsonNode want = c.get("request");
            List<Seen> seen = Collections.synchronizedList(new ArrayList<>());
            Config.Aws aws = aws(f, str(c, "sessionToken"));
            // Signed for the real endpoint, connected to the fake.
            new SmsGateways.Sns(aws, clock(f), null, server(200, seen)).send(str(c, "to"), str(c, "text"));

            assertEquals(1, seen.size(), name);
            Seen got = seen.get(0);
            assertEquals(str(want, "method"), got.method(), name);
            assertEquals(str(want, "path"), got.path(), name);
            assertEquals(str(want, "body"), got.body(), name);
            want.get("headers").fields()
                    .forEachRemaining(h -> assertEquals(h.getValue().asText(), got.headers().get(h.getKey()), name));
            assertEquals(want.get("headers").has("X-Amz-Security-Token"),
                    got.headers().containsKey("X-Amz-Security-Token"), name);

            SmsGateways.SigV4 signed = SmsGateways.sign("POST", URI.create(str(want, "url")),
                    want.get("headers").get("Content-Type").asText(),
                    got.body().getBytes(StandardCharsets.UTF_8), "sns", aws, Instant.parse(str(f, "clock")));
            assertEquals(str(c, "canonicalRequest"), signed.canonicalRequest(), name);
            assertEquals(str(c, "stringToSign"), signed.stringToSign(), name);
            assertEquals(str(c, "signature"), signed.signature(), name);
            assertTrue(signed.canonicalRequest().contains("host:" + str(want, "host") + "\n"), name);
        }
    }

    @Test
    void aNonDefaultPortIsSignedAsTheHostThatIsSent() throws Exception {
        JsonNode f = fixture();
        List<Seen> seen = Collections.synchronizedList(new ArrayList<>());
        URI endpoint = server(200, seen);
        new SmsGateways.Sns(aws(f, ""), clock(f), endpoint, null).send("+14155550100", "hi");
        Seen got = seen.get(0);
        assertEquals(endpoint.getRawAuthority(), got.headers().get("Host"));
        SmsGateways.SigV4 signed = SmsGateways.sign("POST", endpoint, got.headers().get("Content-Type"),
                got.body().getBytes(StandardCharsets.UTF_8), "sns", aws(f, ""), Instant.parse(str(f, "clock")));
        assertEquals(signed.headers().get("Authorization"), got.headers().get("Authorization"));
        assertTrue(signed.canonicalRequest().contains("host:" + endpoint.getRawAuthority() + "\n"));
    }

    @Test
    void aLoneSurrogateIsSentAsTheReplacementCharacter() {
        assertTrue(SmsGateways.Sns.form("+14155550100", "a\uD800b").contains("Message=a%EF%BF%BDb&"));
    }

    @Test
    void everyStatusOfTheSharedTableIsMappedAndARedirectIsNotFollowed() throws Exception {
        JsonNode f = fixture();
        assertFalse(f.get("outcomes").isEmpty());
        for (JsonNode o : f.get("outcomes")) {
            int status = o.get("status").asInt();
            List<Seen> seen = Collections.synchronizedList(new ArrayList<>());
            NotificationProvider p = Providers.sms(new SmsGateways.Sns(aws(f, ""), clock(f), null, server(status, seen)));
            Notification n = note("+14155550100");
            if (str(o, "result").equals("ok")) {
                p.send(n);
            } else {
                assertEquals("retry", str(o, "result"), "SNS never fails permanently");
                PortException e = assertThrows(PortException.class, () -> p.send(n));
                assertEquals(str(o, "error"), e.getMessage());
                assertNull(e.getCause());
            }
            assertEquals(1, seen.size(), "status " + status);
        }
    }

    @Test
    void severalNumbersAreAllTriedAndTheErrorsAreJoinedByLine() throws Exception {
        JsonNode f = fixture();
        List<Seen> seen = Collections.synchronizedList(new ArrayList<>());
        NotificationProvider p = Providers.sms(new SmsGateways.Sns(aws(f, ""), clock(f), null, server(500, seen)));
        PortException e = assertThrows(PortException.class, () -> p.send(note("+14155550100", "+14155550101")));
        assertEquals("sns gateway returned status 500\nsns gateway returned status 500", e.getMessage());
        assertEquals(2, seen.size());
    }

    @Test
    void aBadNumberIsPermanentAndNothingIsRequested() throws Exception {
        JsonNode f = fixture();
        JsonNode bad = f.get("invalidNumber");
        List<Seen> seen = Collections.synchronizedList(new ArrayList<>());
        SmsGateways.Sns gateway = new SmsGateways.Sns(aws(f, ""), clock(f), null, server(200, seen));
        assertEquals("sns", gateway.name());
        // Java marks a permanent failure by the exception type, not by Go's message prefix.
        assertEquals(str(bad, "error"), assertThrows(Delivery.PermanentException.class,
                () -> gateway.send(str(bad, "to"), "x")).getMessage());
        assertEquals(str(bad, "error"), assertThrows(Delivery.PermanentException.class,
                () -> Providers.sms(gateway).send(note(str(bad, "to")))).getMessage());
        assertTrue(seen.isEmpty());
    }

    @Test
    void theSettingsOfTheSharedTableAreAcceptedOrRefused() throws Exception {
        for (JsonNode s : fixture().get("settings")) {
            Map<String, String> env = Map.of("SMS_GATEWAY", " SNS ", "SMS_RECIPIENTS", "+14155550100",
                    "AWS_REGION", str(s, "region"), "AWS_ACCESS_KEY_ID", str(s, "accessKeyId"),
                    "AWS_SECRET_ACCESS_KEY", str(s, "secretAccessKey"), "AWS_SESSION_TOKEN", str(s, "sessionToken"));
            String error = str(s, "error");
            Config.Aws aws = new Config.Aws(str(s, "region"), str(s, "accessKeyId"), str(s, "secretAccessKey"),
                    str(s, "sessionToken"));
            if (error.isEmpty()) {
                Config config = Config.load(env);
                assertEquals(aws, config.sms().aws(), str(s, "name"));
                assertEquals("sns", new SmsGateways.Sns(aws, Clock.systemUTC()).name());
                assertTrue(Main.channels(config).byChannel().containsKey(Targets.SMS), str(s, "name"));
            } else {
                assertEquals(error, assertThrows(Config.InvalidConfigException.class, () -> Config.load(env),
                        str(s, "name")).getMessage());
                assertEquals(error, assertThrows(IllegalArgumentException.class,
                        () -> new SmsGateways.Sns(aws, Clock.systemUTC())).getMessage());
            }
        }
    }

    @Test
    void theAwsSettingsAreNotTrimmedAndARegionThatMakesNoAddressIsRefused() {
        Config.Aws aws = Config.load(Map.of("AWS_REGION", " eu ", "AWS_ACCESS_KEY_ID", " id ")).sms().aws();
        assertEquals(" eu ", aws.region());
        assertEquals(" id ", aws.accessKeyId());
        assertThrows(IllegalArgumentException.class,
                () -> new SmsGateways.Sns(new Config.Aws("eu_west", "id", "secret", ""), Clock.systemUTC()));
    }

    @Test
    void aHangingSnsTimesOutAndFailsTheSend() throws Exception {
        JsonNode f = fixture();
        CountDownLatch release = new CountDownLatch(1);
        URI url = hanging(release, ex -> {});
        try {
            SmsGateways.Sns gateway = new SmsGateways.Sns(aws(f, ""), clock(f), null, url, Duration.ofMillis(300));
            PortException e = assertTimeoutPreemptively(Duration.ofSeconds(5),
                    () -> assertThrows(PortException.class, () -> gateway.send("+14155550100", "hi")));
            assertTrue(e.getMessage().startsWith("send sns: "), e.getMessage());
        } finally {
            release.countDown();
        }
    }

    @Test
    void aReplyBodyThatNeverEndsDoesNotHoldTheSend() throws Exception {
        JsonNode f = fixture();
        CountDownLatch release = new CountDownLatch(1);
        URI url = hanging(release, ex -> {
            ex.sendResponseHeaders(200, 0);
            ex.getResponseBody().write("<PublishResponse>".getBytes(StandardCharsets.UTF_8));
            ex.getResponseBody().flush();
        });
        try {
            SmsGateways.Sns gateway = new SmsGateways.Sns(aws(f, ""), clock(f), null, url);
            // Well under the gateway's ten seconds: the body is not waited for.
            assertTimeoutPreemptively(Duration.ofSeconds(5), () -> gateway.send("+14155550100", "hi"));
        } finally {
            release.countDown();
        }
    }

    /** A server that does {@code first} with a request and then keeps the exchange open until released. */
    private URI hanging(CountDownLatch release, HttpHandler first) throws IOException {
        HttpServer s = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        s.createContext("/", ex -> {
            ex.getRequestBody().readAllBytes();
            first.handle(ex);
            try {
                release.await(20, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            ex.close();
        });
        s.start();
        servers.add(s);
        return URI.create("http://127.0.0.1:" + s.getAddress().getPort() + "/");
    }

    @Test
    void theServiceDoesNotStartWithARegionThatMakesNoAddress() {
        Config config = Config.load(Map.of("SMS_GATEWAY", "sns", "SMS_RECIPIENTS", "+14155550100",
                "AWS_REGION", "eu_west", "AWS_ACCESS_KEY_ID", "id", "AWS_SECRET_ACCESS_KEY", "secret"));
        assertThrows(IllegalArgumentException.class, () -> Main.channels(config));
    }

    @Test
    void aCredentialWithAControlCharacterStopsTheStartAndIsNeverRepeated() {
        for (String name : List.of("AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN")) {
            for (String bad : List.of("\n", "\r\n", "\t", "\u0000", "\u007f", "\u00e9")) {
                Map<String, String> env = new java.util.HashMap<>(Map.of("SMS_GATEWAY", "sns", "AWS_REGION", "eu-west-1",
                        "AWS_ACCESS_KEY_ID", "id", "AWS_SECRET_ACCESS_KEY", "secret"));
                env.put(name, "VALUE-DO-NOT-LOG" + bad);
                String message = assertThrows(Config.InvalidConfigException.class, () -> Config.load(env)).getMessage();
                assertTrue(message.startsWith(name + " "), message);
                assertFalse(message.contains("DO-NOT-LOG"), message);
                // Without the SNS gateway these settings are not used, so they stop nothing.
                env.put("SMS_GATEWAY", "mock");
                Config.load(env);
            }
        }
    }

    @Test
    void neitherTheKeyTheTokenNorANumberReachesAnErrorOrALog() throws Exception {
        JsonNode f = fixture();
        String secret = str(f, "secretAccessKey");
        String token = "test-token-DO-NOT-LOG";
        String number = "+14155550100";
        Logger root = (Logger) LoggerFactory.getLogger(org.slf4j.Logger.ROOT_LOGGER_NAME);
        Level before = root.getLevel();
        ListAppender<ILoggingEvent> logs = new ListAppender<>();
        logs.start();
        root.addAppender(logs);
        root.setLevel(Level.DEBUG);
        List<String> errors = new ArrayList<>();
        try {
            URI dead = URI.create("http://127.0.0.1:1/");
            List<SmsGateways.Sns> gateways = List.of(
                    new SmsGateways.Sns(aws(f, token), Clock.systemUTC(), null, server(403, new ArrayList<>())),
                    new SmsGateways.Sns(aws(f, token), Clock.systemUTC(), null, dead),
                    // A token no header can carry: the JDK quotes the value it refuses.
                    new SmsGateways.Sns(aws(f, token + "\n" + token), Clock.systemUTC(), null, dead));
            for (SmsGateways.Sns g : gateways) {
                try (var all = Providers.all(List.of(Providers.sms(g)))) {
                    all.send(note(number));
                } catch (RuntimeException e) {
                    errors.add(e.getMessage());
                }
            }
        } finally {
            root.setLevel(before);
            root.detachAppender(logs);
        }
        assertEquals(3, errors.size(), errors.toString());
        assertTrue(errors.get(1).contains(str(f.get("networkError"), "errorPrefix")), errors.get(1));
        assertTrue(errors.get(2).contains("send sns: invalid request header"), errors.get(2));
        List<String> texts = new ArrayList<>(errors);
        logs.list.forEach(e -> {
            texts.add(e.getFormattedMessage());
            if (e.getThrowableProxy() != null) {
                texts.add(e.getThrowableProxy().getMessage());
            }
        });
        texts.add(aws(f, token).toString());
        texts.add(Config.load(Map.of("AWS_SECRET_ACCESS_KEY", secret, "AWS_SESSION_TOKEN", token)).sms().toString());
        for (String text : texts) {
            assertFalse(text.contains(secret) || text.contains(token) || text.contains(number), text);
        }
    }

    private static Notification note(String... numbers) {
        return new Notification("Build failed", "main is red", "agent", "owner", "grp",
                new Targets(null, null, null, List.of(numbers)));
    }
}
