package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Delivery;
import com.agentpulse.notification.application.Dispatcher;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Ports.SmsGateway;
import com.agentpulse.notification.application.Targets;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.Test;

import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneId;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The SMS gateways, the SMS provider, the concurrent fan-out and the daily cap. */
class SmsGatewaysTest {
    private static final String NUMBER = "+14155550100";

    private static Notification note(Targets targets) {
        return new Notification("Build failed", "main is red", "agent", "owner", "grp", targets);
    }

    private static Targets sms(String... numbers) {
        return new Targets(null, null, null, List.of(numbers));
    }

    // ---- HTTP gateway ------------------------------------------------------------------------------------------

    private record Seen(String body, String contentType, String auth) {}

    private HttpServer server(int status, AtomicReference<Seen> seen, String location) throws Exception {
        HttpServer s = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        s.createContext("/", ex -> {
            seen.set(new Seen(new String(ex.getRequestBody().readAllBytes(), StandardCharsets.UTF_8),
                    ex.getRequestHeaders().getFirst("Content-Type"), ex.getRequestHeaders().getFirst("Authorization")));
            if (location != null) {
                ex.getResponseHeaders().add("Location", location);
            }
            ex.sendResponseHeaders(status, -1);
            ex.close();
        });
        s.start();
        return s;
    }

    private static String url(HttpServer s, String path) {
        return "http://127.0.0.1:" + s.getAddress().getPort() + path;
    }

    @Test
    void theHttpBodyIsByteForByteWhatTheSharedFixtureSays() throws Exception {
        JsonNode cases = new ObjectMapper().readTree(Files.readString(Path.of("../../docs/contract/providers/sms-http.json")));
        for (JsonNode c : cases.get("bodyTemplate")) {
            AtomicReference<Seen> seen = new AtomicReference<>();
            HttpServer s = server(200, seen, null);
            try {
                new SmsGateways.Http(url(s, "/send"), Map.of(), c.get("template").asText())
                        .send(c.get("to").asText(), c.get("text").asText());
                assertEquals(c.get("body").asText(), seen.get().body(), c.get("name").asText());
            } finally {
                s.stop(0);
            }
        }
    }

    @Test
    void headersAreSentAndAValueContainingAPlaceholderIsNotExpandedTwice() throws Exception {
        AtomicReference<Seen> seen = new AtomicReference<>();
        HttpServer s = server(200, seen, null);
        try {
            new SmsGateways.Http(url(s, "/send"), Map.of("Authorization", "Bearer abc"), null).send(NUMBER, "{{to}}");
            assertEquals("Bearer abc", seen.get().auth());
            assertEquals("application/json", seen.get().contentType());
            assertEquals("{\"to\":\"+14155550100\",\"text\":\"{{to}}\"}", seen.get().body());
        } finally {
            s.stop(0);
        }
    }

    @Test
    void aRedirectIsNotFollowedAndAFailureNeverRepeatsTheUrlOrTheBody() throws Exception {
        AtomicReference<Seen> seen = new AtomicReference<>();
        HttpServer s = server(302, seen, "http://127.0.0.1:1/elsewhere");
        try {
            SmsGateway g = new SmsGateways.Http(url(s, "/send?token=SECRET"), Map.of(), null);
            PortException e = assertThrows(PortException.class, () -> g.send(NUMBER, "secret text"));
            assertEquals("http gateway returned status 302", e.getMessage());
        } finally {
            s.stop(0);
        }
        HttpServer down = server(500, seen, null);
        String dead = url(down, "/send?token=SECRET");
        down.stop(0);
        PortException refused = assertThrows(PortException.class,
                () -> new SmsGateways.Http(dead, Map.of(), null).send(NUMBER, "secret text"));
        assertFalse(refused.getMessage().contains("SECRET") || refused.getMessage().contains("127.0.0.1")
                || refused.getMessage().contains(NUMBER), refused.getMessage());
    }

    @Test
    void aBadNumberOrAddressIsRefusedBeforeAnythingIsSent() {
        assertThrows(IllegalArgumentException.class, () -> new SmsGateways.Http("ftp://x/y", Map.of(), null));
        assertThrows(IllegalArgumentException.class, () -> new SmsGateways.Http("not a url", Map.of(), null));
        assertThrows(Delivery.PermanentException.class,
                () -> new SmsGateways.Http("http://127.0.0.1:1/x", Map.of(), null).send("0123", "hi"));
    }

    @Test
    void theMockRecordsTextsAndRefusesBadNumbers() {
        SmsGateways.Mock mock = new SmsGateways.Mock();
        mock.send(NUMBER, "hi");
        assertEquals(List.of(new SmsGateways.Message(NUMBER, "hi")), mock.sent());
        assertThrows(Delivery.PermanentException.class, () -> mock.send("nope", "hi"));
        assertEquals("mock", mock.name());
    }

    // ---- provider ---------------------------------------------------------------------------------------------

    private static final class Recording implements SmsGateway {
        final List<String> sent = Collections.synchronizedList(new ArrayList<>());
        String failOn = "";

        @Override public String name() { return "recording"; }

        @Override public void send(String to, String text) {
            if (to.equals(failOn)) {
                throw new PortException("down for " + Sms2.last4(to), null);
            }
            sent.add(to + "|" + text);
        }
    }

    private static final class Sms2 {
        static String last4(String s) { return s.substring(s.length() - 4); }
    }

    @Test
    void theProviderTextsEveryNumberWithTheFoldedText() {
        Recording g = new Recording();
        Providers.sms(g).send(note(sms(NUMBER, "+14155550101")));
        assertEquals(List.of(NUMBER + "|Build failed: main is red", "+14155550101|Build failed: main is red"), g.sent);
    }

    @Test
    void withoutNumbersTheProviderDoesNothing() {
        Recording g = new Recording();
        Providers.sms(g).send(note(Targets.none()));
        assertTrue(g.sent.isEmpty());
    }

    @Test
    void aBadNumberIsPermanentAndNothingIsSent() {
        Recording g = new Recording();
        assertThrows(Delivery.PermanentException.class, () -> Providers.sms(g).send(note(sms(NUMBER, "12345"))));
        assertTrue(g.sent.isEmpty(), "numbers are checked before the first send");
    }

    @Test
    void failuresAreJoinedAndTheOtherNumbersAreStillTried() {
        Recording g = new Recording();
        g.failOn = NUMBER;
        PortException e = assertThrows(PortException.class,
                () -> Providers.sms(g).send(note(sms(NUMBER, "+14155550101"))));
        assertEquals("down for 0100", e.getMessage());
        assertEquals(1, g.sent.size());
    }

    // ---- fan-out ----------------------------------------------------------------------------------------------

    private static NotificationProvider provider(String name, Runnable action) {
        return new NotificationProvider() {
            @Override public void send(Notification n) { action.run(); }
            @Override public String name() { return name; }
        };
    }

    @Test
    void everyProviderIsCalledOnceAtTheSameTimeAndFailuresAreJoinedInOrder() {
        AtomicInteger inFlight = new AtomicInteger();
        AtomicInteger peak = new AtomicInteger();
        AtomicInteger calls = new AtomicInteger();
        Runnable slow = () -> {
            peak.accumulateAndGet(inFlight.incrementAndGet(), Math::max);
            calls.incrementAndGet();
            try {
                Thread.sleep(150);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            inFlight.decrementAndGet();
        };
        NotificationProvider all = Providers.all(List.of(
                provider("a", slow),
                provider("b", () -> { slow.run(); throw new PortException("b broke", null); }),
                provider("c", slow),
                provider("d", () -> { slow.run(); throw new PortException("d broke", null); })));
        PortException e = assertThrows(PortException.class, () -> all.send(note(Targets.none())));
        assertEquals("b: b broke; d: d broke", e.getMessage());
        assertEquals(4, calls.get());
        assertTrue(peak.get() > 1, "they ran concurrently, peak " + peak.get());
        assertEquals("a+b+c+d", all.name());
    }

    @Test
    void aSlowProviderDoesNotDelayTheOthersFromStarting() throws Exception {
        java.util.concurrent.CountDownLatch fastDone = new java.util.concurrent.CountDownLatch(1);
        NotificationProvider all = Providers.all(List.of(
                provider("slow", () -> {
                    try {
                        assertTrue(fastDone.await(5, java.util.concurrent.TimeUnit.SECONDS));
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                    }
                }),
                provider("fast", fastDone::countDown)));
        all.send(note(Targets.none()));
        assertEquals(0, fastDone.getCount());
    }

    // ---- daily cap --------------------------------------------------------------------------------------------

    private static final class Manual extends Clock {
        Instant now = Instant.parse("2026-03-10T23:59:00Z");
        @Override public ZoneId getZone() { return ZoneOffset.UTC; }
        @Override public Clock withZone(ZoneId zone) { return this; }
        @Override public Instant instant() { return now; }
    }

    private static Delivery.Job pending(String id, Instant now) {
        return Delivery.Job.pending(id, "sms", "standard", "t", "m", "g", now);
    }

    @Test
    void theCapStopsQueuedTextsAtTheLimitPerUtcDayAndZeroTurnsItOff() {
        Manual clock = new Manual();
        MemoryStores.Deliveries store = new MemoryStores.Deliveries();
        Recording g = new Recording();
        Map<String, NotificationProvider> providers = Map.of("sms", Providers.sms(g));
        Dispatcher d = new Dispatcher(store, sms(NUMBER), providers, clock, 5, Duration.ofSeconds(30))
                .withDailyCap("sms", 2);
        for (int i = 1; i <= 3; i++) {
            store.enqueue(pending("e" + i, clock.now));
        }
        assertEquals(3, d.runOnce());
        assertEquals(2, g.sent.size());
        assertEquals(Map.of("sent", 2, "dead", 1), store.counts());
        Delivery.Job dead = store.list(10).stream().filter(j -> j.status().equals("dead")).findFirst().orElseThrow();
        assertEquals("daily limit of 2 sms messages reached", dead.lastError());

        clock.now = Instant.parse("2026-03-11T00:01:00Z");
        store.enqueue(pending("e4", clock.now));
        assertEquals(1, d.runOnce(), "a new UTC day starts a new count");
        assertEquals(3, g.sent.size());

        Dispatcher unlimited = new Dispatcher(store, sms(NUMBER), providers, clock, 5, Duration.ofSeconds(30))
                .withDailyCap("sms", 0);
        for (int i = 5; i <= 9; i++) {
            store.enqueue(pending("e" + i, clock.now));
        }
        unlimited.runOnce();
        assertEquals(8, g.sent.size(), "0 means no cap");
    }

    @Test
    void countSentCountsOnlySentJobsOfTheChannelSince() {
        MemoryStores.Deliveries store = new MemoryStores.Deliveries();
        Instant t = Instant.parse("2026-03-10T10:00:00Z");
        store.enqueue(pending("a", t));
        store.enqueue(Delivery.Job.pending("b", "email", "standard", "t", "m", "g", t));
        store.enqueue(pending("c", t));
        String a = store.list(10).stream().filter(j -> j.eventId().equals("a")).findFirst().orElseThrow().id();
        String b = store.list(10).stream().filter(j -> j.eventId().equals("b")).findFirst().orElseThrow().id();
        store.complete(a, t);
        store.complete(b, t);
        assertEquals(1, store.countSent("sms", t));
        assertEquals(0, store.countSent("sms", t.plusSeconds(1)), "sent before the cut-off is not counted");
        assertEquals(1, store.countSent("email", t));
        assertInstanceOf(Integer.class, store.countSent("slack", t));
    }
}
