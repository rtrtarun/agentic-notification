package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.infrastructure.Providers;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.sun.net.httpserver.HttpServer;
import org.junit.jupiter.api.Test;

import java.net.InetSocketAddress;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneId;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.stream.Collectors;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The channel list and the test send: Go's cases from {@code pkg/channels/channels_test.go}. */
class ChannelsTest {
    private static final String SLACK = "https://hooks.slack.com/services/T000/B000/SECRETSECRET";
    private static final String TEAMS = "https://acme.webhook.office.com/webhookb2/SECRET";

    private final List<Notification> sent = new ArrayList<>();
    private RuntimeException failure;
    private final NotificationProvider provider = new NotificationProvider() {
        @Override
        public void send(Notification n) {
            sent.add(n);
            if (failure != null) {
                throw failure;
            }
        }

        @Override
        public String name() {
            return "fake";
        }
    };

    private static final class Ticking extends Clock {
        Instant now = Instant.parse("2026-06-01T12:00:00Z");

        @Override public Instant instant() { return now; }
        @Override public ZoneId getZone() { return ZoneOffset.UTC; }
        @Override public Clock withZone(ZoneId zone) { return this; }
    }

    private static Channels.Settings settings(String smtpHost, String sender, boolean novu, List<String> emails,
                                              String slack, String teams, String gateway, List<String> numbers) {
        return new Channels.Settings(smtpHost, sender, novu, emails, slack, teams, gateway, numbers, List.of(),
                List.of());
    }

    private static Channels.Settings full() {
        return settings("smtp.example.com", "alerts@example.com", false, List.of("alice@example.com", "bob@corp.io"),
                SLACK, TEAMS, "mock", List.of("+14155550100"));
    }

    private static Channels.Settings none() {
        return settings("", "", false, List.of(), "", "", "", List.of());
    }

    private static Map<String, Channels.Channel> byId(Channels.Settings s) {
        return Channels.describe(s).stream().collect(Collectors.toMap(Channels.Channel::id, c -> c));
    }

    private Channels.Tester tester(Channels.Settings s, Clock clock) {
        return new Channels.Tester(provider, s, Channels.TEST_GAP, clock);
    }

    @Test
    void everyTargetIsMaskedAndTheOrderIsFixed() {
        List<Channels.Channel> list = Channels.describe(full());
        assertEquals(List.of("email", "slack", "teams", "sms"), list.stream().map(Channels.Channel::id).toList());
        assertEquals(List.of("a***@example.com, b***@corp.io", "hooks.slack.com/…", "acme.webhook.office.com/…",
                "+14*******00"), list.stream().map(Channels.Channel::target).toList());
        for (Channels.Channel c : list) {
            assertTrue(c.configured());
            assertEquals(List.of("critical"), c.receives());
            assertFalse(c.setup().isEmpty());
        }
        assertFalse(full().toString().contains("SECRET") || full().toString().contains("alice"));
    }

    @Test
    void masksOfUnusualValuesStillHideThem() {
        assertEquals("***", Channels.maskEmail("nobody"));
        assertEquals("***", Channels.maskEmail("@example.com"));
        assertEquals("é***@x.io", Channels.maskEmail("élodie@x.io"));
        assertEquals("localhost/…", Channels.hostOnly("https://localhost/hooks/secret-path"));
        assertEquals("h.example/…", Channels.hostOnly("https://user:pass@h.example:8443/a b?c=SECRET"));
        assertEquals("::1/…", Channels.hostOnly("http://[::1]:9/SECRET"));
        assertEquals("my_host/…", Channels.hostOnly("http://my_host/SECRET"));
        for (String bad : List.of("hooks.slack.com/SECRET", "https:///SECRET", "http://[::1/SECRET",
                "http://user:pa/SECRET@h", "http://a b/SECRET", "")) {
            assertEquals("configured", Channels.hostOnly(bad), bad);
        }
    }

    @Test
    void configuredRules() {
        for (Channels.Channel c : Channels.describe(none())) {
            assertFalse(c.configured(), c.id());
            assertEquals("", c.target());
            assertEquals("", c.mode());
        }
        List<String> to = List.of("alice@example.com");
        assertFalse(byId(settings("h", "s@x.io", false, List.of(), "", "", "", List.of())).get("email").configured(),
                "no recipients");
        assertFalse(byId(settings("h", "", false, to, "", "", "", List.of())).get("email").configured(), "no sender");
        assertFalse(byId(settings("", "s@x.io", false, to, "", "", "", List.of())).get("email").configured(), "no host");
        assertTrue(byId(settings("", "", true, to, "", "", "", List.of())).get("email").configured(), "Novu");
        assertFalse(byId(settings("", "", true, List.of(), "", "", "", List.of())).get("email").configured());
        List<String> numbers = List.of("+14155550100");
        assertFalse(byId(settings("", "", false, List.of(), "", "", "", numbers)).get("sms").configured());
        assertFalse(byId(settings("", "", false, List.of(), "", "", "mock", List.of())).get("sms").configured());
        assertEquals("mock", byId(settings("", "", false, List.of(), "", "", "mock", numbers)).get("sms").mode());
        assertEquals("", byId(settings("", "", false, List.of(), "", "", "sns", numbers)).get("sms").mode());
    }

    @Test
    void receivesFollowsTheRouteTable() {
        Map<String, Channels.Channel> list = byId(new Channels.Settings("", "", false, List.of(), "", "", "", List.of(),
                List.of("slack", "email"), List.of("slack")));
        assertEquals(List.of("critical", "standard", "background"), list.get("slack").receives());
        assertEquals(List.of("critical", "standard"), list.get("email").receives());
        assertEquals(List.of("critical"), list.get("teams").receives());
    }

    @Test
    void aTestReachesOnlyTheChosenChannel() {
        Channels.Tester tester = tester(full(), new Ticking());
        for (String id : List.of("email", "slack", "teams", "sms")) {
            tester.test(id);
            Notification n = sent.get(sent.size() - 1);
            assertEquals(List.of(id), n.targets().channels());
            assertEquals("[TEST] Attention channel check", n.title());
            assertEquals("channel-test", n.agentGroup());
        }
        assertEquals(List.of("alice@example.com", "bob@corp.io"), sent.get(0).targets().email());
        assertEquals(List.of(SLACK), sent.get(1).targets().slack());
    }

    @Test
    void rejectedTestsSendNothingAndASendFailureComesBack() {
        Channels.Tester tester = tester(settings("", "", false, List.of(), SLACK, "", "", List.of()), new Ticking());
        assertThrows(Channels.UnknownChannelException.class, () -> tester.test("pager"));
        for (String id : List.of("email", "teams", "sms")) {
            assertThrows(Channels.NotConfiguredException.class, () -> tester.test(id));
        }
        assertTrue(sent.isEmpty());
        failure = new PortException("down", null);
        assertSame(failure, assertThrows(PortException.class, () -> tester.test("slack")));
        assertThrows(Channels.TooSoonException.class, () -> tester.test("slack"), "a failed send starts the gap too");
    }

    @Test
    void slackAndTeamsPostAMessageLabelledAsATest() throws Exception {
        List<String> posted = new CopyOnWriteArrayList<>();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/", x -> {
            posted.add(new ObjectMapper().readTree(x.getRequestBody()).get("text").asText());
            x.sendResponseHeaders(200, -1);
            x.close();
        });
        server.start();
        try {
            String url = "http://127.0.0.1:" + server.getAddress().getPort() + "/hook";
            Channels.Tester tester = new Channels.Tester(Providers.webhook(false),
                    settings("", "", false, List.of(), url, url, "", List.of()), Channels.TEST_GAP, new Ticking());
            tester.test("slack");
            tester.test("teams");
        } finally {
            server.stop(0);
        }
        assertEquals(2, posted.size());
        for (String text : posted) {
            assertTrue(text.startsWith("[TEST] This is a test message from the Attention console."), text);
        }
    }

    @Test
    void theGapIsPerChannel() {
        Ticking clock = new Ticking();
        Channels.Tester tester = tester(full(), clock);
        tester.test("slack");
        assertThrows(Channels.TooSoonException.class, () -> tester.test("slack"));
        tester.test("teams");
        clock.now = clock.now.plus(Channels.TEST_GAP).minusMillis(1);
        assertThrows(Channels.TooSoonException.class, () -> tester.test("slack"));
        clock.now = clock.now.plus(Duration.ofMillis(1));
        tester.test("slack");
        assertEquals(3, sent.size());
    }
}
