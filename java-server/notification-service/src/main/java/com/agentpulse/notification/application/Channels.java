package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.regex.Pattern;

/**
 * The delivery channels as people see them, and a test send through one of them: the Go service's
 * {@code pkg/channels}. Secrets never leave this class: addresses and numbers are masked, and a Slack or Teams
 * webhook URL is reduced to its host because the path is the credential.
 */
public final class Channels {
    /** The shortest time between two tests of one channel. */
    public static final Duration TEST_GAP = Duration.ofSeconds(10);
    static final String TEST_TITLE = "[TEST] Attention channel check";
    /** Labelled here as well as in the title: Slack and Teams post the message only. */
    static final String TEST_MESSAGE = "[TEST] This is a test message from the Attention console. No action is needed.";
    private static final String CRITICAL = "critical";
    private static final Pattern SCHEME = Pattern.compile("^([A-Za-z][A-Za-z0-9+.-]*:)?//");
    private static final Pattern PORT = Pattern.compile("(:\\d*)?");

    private Channels() {}

    /**
     * What the channels are configured with. {@code smsGateway} is empty when text messages are off. The last two
     * lists are the channel ids standard and background events are routed to.
     */
    public record Settings(String smtpHost, String smtpSender, boolean novuConfigured, List<String> emailRecipients,
                           String slackWebhookUrl, String teamsWebhookUrl, String smsGateway,
                           List<String> smsRecipients, List<String> standardChannels,
                           List<String> backgroundChannels) {
        /** Never prints a URL, an address or a number. */
        @Override
        public String toString() {
            return "Channels.Settings";
        }
    }

    /**
     * One channel. {@code target} is always masked and empty when the channel is not configured; {@code mode} is
     * {@code mock} when messages never leave the service and empty otherwise.
     */
    public record Channel(String id, String name, boolean configured, String target, List<String> receives,
                          String setup, String mode) {}

    /** No channel has this id. */
    public static final class UnknownChannelException extends RuntimeException {
        public UnknownChannelException() {
            super("unknown channel");
        }
    }

    /** The channel exists but is not set up. */
    public static final class NotConfiguredException extends RuntimeException {
        public NotConfiguredException() {
            super("channel is not configured");
        }
    }

    /** The channel was tested less than the gap ago. */
    public static final class TooSoonException extends RuntimeException {
        public TooSoonException() {
            super("a test was just sent; wait a few seconds");
        }
    }

    /** Every channel, in the order email, slack, teams, sms. */
    public static List<Channel> describe(Settings s) {
        boolean email = (s.novuConfigured() || (!s.smtpHost().isEmpty() && !s.smtpSender().isEmpty()))
                && !s.emailRecipients().isEmpty();
        boolean slack = !s.slackWebhookUrl().isEmpty();
        boolean teams = !s.teamsWebhookUrl().isEmpty();
        boolean sms = !s.smsGateway().isEmpty() && !s.smsRecipients().isEmpty();
        return List.of(
                new Channel(Targets.EMAIL, "Email", email,
                        email ? String.join(", ", s.emailRecipients().stream().map(Channels::maskEmail).toList()) : "",
                        receives(s, Targets.EMAIL),
                        "NOVU_API_KEY, or SMTP_HOST and SMTP_SENDER, plus DEFAULT_NOTIFY_EMAIL", ""),
                new Channel(Targets.SLACK, "Slack", slack, slack ? hostOnly(s.slackWebhookUrl()) : "",
                        receives(s, Targets.SLACK), "SLACK_WEBHOOK_URL", ""),
                new Channel(Targets.TEAMS, "Microsoft Teams", teams, teams ? hostOnly(s.teamsWebhookUrl()) : "",
                        receives(s, Targets.TEAMS), "TEAMS_WEBHOOK_URL", ""),
                new Channel(Targets.SMS, "SMS", sms,
                        sms ? String.join(", ", s.smsRecipients().stream().map(Sms::mask).toList()) : "",
                        receives(s, Targets.SMS), "SMS_GATEWAY (mock, http or sns) and SMS_RECIPIENTS",
                        sms && s.smsGateway().equals("mock") ? "mock" : ""));
    }

    private static List<String> receives(Settings s, String id) {
        List<String> out = new ArrayList<>(List.of(CRITICAL));
        if (s.standardChannels().contains(id)) {
            out.add("standard");
        }
        if (s.backgroundChannels().contains(id)) {
            out.add("background");
        }
        return out;
    }

    /** Keeps the first letter and the domain: {@code alice@example.com} becomes {@code a***@example.com}. */
    public static String maskEmail(String address) {
        int at = address.lastIndexOf('@');
        if (at <= 0) {
            return "***";
        }
        return address.substring(0, address.offsetByCodePoints(0, 1)) + "***" + address.substring(at);
    }

    /**
     * {@code host/…} for a webhook URL, hiding the secret path; {@code configured} when no host can be read. The URL
     * is read by hand because {@code java.net.URI} refuses URLs and host names that the Go service accepts.
     */
    static String hostOnly(String url) {
        var scheme = SCHEME.matcher(url);
        if (!scheme.find()) {
            return "configured";
        }
        int end = scheme.end();
        while (end < url.length() && "/?#".indexOf(url.charAt(end)) < 0) {
            end++;
        }
        String authority = url.substring(scheme.end(), end);
        authority = authority.substring(authority.lastIndexOf('@') + 1);
        String host;
        String port;
        if (authority.startsWith("[")) {
            int close = authority.indexOf(']');
            if (close < 0) {
                return "configured";
            }
            host = authority.substring(1, close);
            port = authority.substring(close + 1);
        } else {
            int colon = authority.lastIndexOf(':');
            host = colon < 0 ? authority : authority.substring(0, colon);
            port = colon < 0 ? "" : authority.substring(colon);
        }
        if (host.isEmpty() || !PORT.matcher(port).matches()
                || host.chars().anyMatch(c -> c <= ' ' || c == 0x7F)) {
            return "configured";
        }
        return host + "/…";
    }

    /**
     * Sends one labelled message through one channel. It talks to the provider only: nothing is stored, queued or
     * counted against the SMS daily cap, and the pipeline is not involved.
     */
    public static final class Tester {
        private final NotificationProvider provider;
        private final Settings settings;
        private final Duration gap;
        private final Clock clock;
        private final Map<String, Instant> last = new HashMap<>();

        /** {@code gap} is the shortest time between tests of one channel, so the button cannot flood it. */
        public Tester(NotificationProvider provider, Settings settings, Duration gap, Clock clock) {
            this.provider = provider;
            this.settings = settings;
            this.gap = gap;
            this.clock = clock;
        }

        /**
         * Sends the test through the channel's targets only, so a Slack test never emails anyone. Throws
         * {@link UnknownChannelException}, {@link NotConfiguredException}, {@link TooSoonException}, or what the
         * provider throws. A failed send still starts the gap.
         */
        public void test(String id) {
            Channel channel = describe(settings).stream().filter(c -> c.id().equals(id)).findFirst()
                    .orElseThrow(UnknownChannelException::new);
            if (!channel.configured()) {
                throw new NotConfiguredException();
            }
            Targets targets = new Targets(settings.emailRecipients(), one(settings.slackWebhookUrl()),
                    one(settings.teamsWebhookUrl()), settings.smsRecipients()).only(id);
            synchronized (last) {
                Instant now = clock.instant();
                Instant previous = last.get(id);
                if (previous != null && Duration.between(previous, now).compareTo(gap) < 0) {
                    throw new TooSoonException();
                }
                last.put(id, now);
            }
            provider.send(new Notification(TEST_TITLE, TEST_MESSAGE, "attention-orchestration", "", "channel-test",
                    targets));
        }

        private static List<String> one(String url) {
            return url.isEmpty() ? List.of() : List.of(url);
        }
    }
}
