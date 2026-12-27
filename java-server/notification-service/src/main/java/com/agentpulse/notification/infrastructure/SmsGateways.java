package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Delivery;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Ports.SmsGateway;
import com.agentpulse.notification.application.Sms;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;

/** The SMS gateways behind {@link SmsGateway}, the same as Go's {@code pkg/sms}. */
public final class SmsGateways {
    private static final Logger LOG = LoggerFactory.getLogger(SmsGateways.class);
    private static final Duration TIMEOUT = Duration.ofSeconds(10);
    /** Used when SMS_HTTP_BODY is not set. */
    public static final String DEFAULT_BODY_TEMPLATE = "{\"to\":\"{{to}}\",\"text\":\"{{text}}\"}";

    private SmsGateways() {}

    /** One text recorded by the mock gateway. */
    public record Message(String to, String text) {}

    /** The development gateway. It sends nothing; it logs the masked number and keeps what would have been sent. */
    public static final class Mock implements SmsGateway {
        private final List<Message> sent = Collections.synchronizedList(new ArrayList<>());

        @Override
        public String name() {
            return "mock";
        }

        @Override
        public void send(String to, String text) {
            if (!Sms.validNumber(to)) {
                throw new Delivery.PermanentException("sms number must be E.164, for example +14155550100");
            }
            sent.add(new Message(to, text));
            LOG.info("sms (mock, not sent) to={} chars={}", Sms.mask(to), text.codePointCount(0, text.length()));
        }

        /** A copy of the recorded messages. */
        public List<Message> sent() {
            synchronized (sent) {
                return List.copyOf(sent);
            }
        }
    }

    /** Posts a JSON body to any SMS API. Redirects are never followed, and errors never repeat the URL or the body. */
    public static final class Http implements SmsGateway {
        private final URI uri;
        private final Map<String, String> headers;
        private final String template;
        private final HttpClient client = HttpClient.newBuilder().connectTimeout(TIMEOUT)
                .followRedirects(HttpClient.Redirect.NEVER).build();

        /** @throws IllegalArgumentException when the URL is not an http(s) address */
        public Http(String rawUrl, Map<String, String> headers, String template) {
            URI parsed;
            try {
                parsed = URI.create(rawUrl);
            } catch (IllegalArgumentException e) {
                throw new IllegalArgumentException("sms http url must be an http(s) address");
            }
            String scheme = parsed.getScheme();
            if (!("https".equals(scheme) || "http".equals(scheme)) || parsed.getHost() == null) {
                throw new IllegalArgumentException("sms http url must be an http(s) address");
            }
            this.uri = parsed;
            this.headers = headers == null ? Map.of() : Map.copyOf(headers);
            this.template = template == null || template.isEmpty() ? DEFAULT_BODY_TEMPLATE : template;
        }

        @Override
        public String name() {
            return "http";
        }

        @Override
        public void send(String to, String text) {
            if (!Sms.validNumber(to)) {
                throw new Delivery.PermanentException("sms number must be E.164, for example +14155550100");
            }
            String body = body(to, text);
            HttpRequest.Builder request = HttpRequest.newBuilder(uri).timeout(TIMEOUT)
                    .header("Content-Type", "application/json")
                    .POST(HttpRequest.BodyPublishers.ofString(body));
            headers.forEach(request::setHeader);
            try {
                HttpResponse<Void> response = client.send(request.build(), HttpResponse.BodyHandlers.discarding());
                if (response.statusCode() / 100 != 2) {
                    throw new PortException("http gateway returned status " + response.statusCode(), null);
                }
            } catch (IOException e) {
                // The exception text can hold the URL, which can hold a token; only its type is kept.
                throw new PortException("send sms: " + e.getClass().getSimpleName(), null);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new PortException("send sms: interrupted", null);
            }
        }

        /** The request body: the template with the two placeholders replaced by JSON-escaped values. */
        String body(String to, String text) {
            // One pass, so a value that itself contains "{{text}}" is never expanded twice.
            StringBuilder out = new StringBuilder();
            int i = 0;
            while (i < template.length()) {
                if (template.startsWith("{{to}}", i)) {
                    out.append(jsonEscape(to));
                    i += "{{to}}".length();
                } else if (template.startsWith("{{text}}", i)) {
                    out.append(jsonEscape(text));
                    i += "{{text}}".length();
                } else {
                    out.append(template.charAt(i++));
                }
            }
            return out.toString();
        }
    }

    /**
     * Escapes {@code s} for use inside a JSON string, byte for byte as Go's {@code json.Marshal} does: {@code < > &}
     * and U+2028 and U+2029 are written as {@code \}{@code uXXXX}, and the other control characters likewise.
     */
    static String jsonEscape(String s) {
        StringBuilder out = new StringBuilder(s.length() + 8);
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '"' -> out.append("\\\"");
                case '\\' -> out.append("\\\\");
                case '\n' -> out.append("\\n");
                case '\r' -> out.append("\\r");
                case '\t' -> out.append("\\t");
                case '\b' -> out.append("\\b");
                case '\f' -> out.append("\\f");
                case '<', '>', '&', '\u2028', '\u2029' -> out.append(String.format("\\u%04x", (int) c));
                default -> {
                    if (c < 0x20) {
                        out.append(String.format("\\u%04x", (int) c));
                    } else {
                        out.append(c);
                    }
                }
            }
        }
        return out.toString();
    }
}
