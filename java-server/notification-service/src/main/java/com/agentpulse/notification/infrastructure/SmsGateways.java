package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Delivery;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Ports.SmsGateway;
import com.agentpulse.notification.application.Sms;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HexFormat;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.StringJoiner;
import java.util.TreeMap;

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
            try {
                headers.forEach(request::setHeader);
            } catch (IllegalArgumentException e) {
                // A refused header is quoted in the exception text, and its value can be a key.
                throw new PortException("send sms: a header in SMS_HTTP_HEADERS cannot be sent", null);
            }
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
     * Publishes text messages through Amazon SNS with the Query API, signed with Signature Version 4 in house, as the
     * Go service's {@code pkg/sms/sns.go} does. Every non-2xx status is retried, redirects are never followed, the
     * reply body is never read, and errors never hold a key, a token or a number.
     */
    public static final class Sns implements SmsGateway {
        private static final String CONTENT_TYPE = "application/x-www-form-urlencoded; charset=utf-8";

        private final Config.Aws aws;
        private final Clock clock;
        private final URI endpoint;
        private final URI sendTo;
        private final Duration timeout;
        private final HttpClient client = HttpClient.newBuilder().connectTimeout(TIMEOUT)
                .followRedirects(HttpClient.Redirect.NEVER).build();

        /** @throws IllegalArgumentException when the region or a key is missing */
        public Sns(Config.Aws aws, Clock clock) {
            this(aws, clock, null, null);
        }

        /**
         * @param endpoint the address requests are signed for; null means the region's public SNS endpoint
         * @param sendTo   only for tests: where to connect instead, keeping the signature of {@code endpoint},
         *                 because {@code java.net.http} does not let a caller set {@code Host}. Null means endpoint.
         */
        public Sns(Config.Aws aws, Clock clock, URI endpoint, URI sendTo) {
            this(aws, clock, endpoint, sendTo, TIMEOUT);
        }

        /** As above, with a shorter reply timeout for tests. */
        Sns(Config.Aws aws, Clock clock, URI endpoint, URI sendTo, Duration timeout) {
            this.timeout = timeout;
            if (!aws.complete()) {
                throw new IllegalArgumentException(Config.Aws.SNS_NEEDS);
            }
            this.aws = aws;
            this.clock = clock;
            this.endpoint = endpoint != null ? endpoint : URI.create("https://sns." + aws.region() + ".amazonaws.com/");
            if (this.endpoint.getHost() == null) {
                throw new IllegalArgumentException("AWS_REGION does not make a valid SNS address");
            }
            this.sendTo = sendTo != null ? sendTo : this.endpoint;
        }

        @Override
        public String name() {
            return "sns";
        }

        @Override
        public void send(String to, String text) {
            if (!Sms.validNumber(to)) {
                throw new Delivery.PermanentException("sms number must be E.164, for example +14155550100");
            }
            byte[] body = form(to, text).getBytes(StandardCharsets.US_ASCII);
            SigV4 signed = sign("POST", endpoint, CONTENT_TYPE, body, "sns", aws, clock.instant());
            try {
                HttpRequest.Builder request = HttpRequest.newBuilder(sendTo).timeout(timeout)
                        .POST(HttpRequest.BodyPublishers.ofByteArray(body));
                signed.headers().forEach(request::header);
                // Only the status matters. Closing the unread stream means a reply that never ends cannot hold us.
                HttpResponse<InputStream> response = client.send(request.build(), HttpResponse.BodyHandlers.ofInputStream());
                response.body().close();
                if (response.statusCode() / 100 != 2) {
                    throw new PortException("sns gateway returned status " + response.statusCode(), null);
                }
            } catch (IllegalArgumentException e) {
                // The JDK quotes a header value it refuses, and that value can be the session token.
                throw new PortException("send sns: invalid request header", null);
            } catch (IOException e) {
                throw new PortException("send sns: " + e.getClass().getSimpleName(), null);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new PortException("send sns: interrupted", null);
            }
        }

        /** The Publish form, keys sorted and escaped exactly as Go's {@code url.Values.Encode} does. */
        static String form(String to, String text) {
            Map<String, String> fields = new TreeMap<>();
            fields.put("Action", "Publish");
            fields.put("Version", "2010-03-31");
            fields.put("PhoneNumber", to);
            fields.put("Message", text);
            fields.put("MessageAttributes.entry.1.Name", "AWS.SNS.SMS.SMSType");
            fields.put("MessageAttributes.entry.1.Value.DataType", "String");
            fields.put("MessageAttributes.entry.1.Value.StringValue", "Transactional");
            StringJoiner out = new StringJoiner("&");
            fields.forEach((k, v) -> out.add(escape(k) + "=" + escape(v)));
            return out.toString();
        }

        /**
         * Go's {@code url.QueryEscape}. {@code java.net.URLEncoder} differs: it leaves {@code *} bare and escapes
         * {@code ~}, which would change the bytes that are signed.
         */
        private static String escape(String s) {
            // A lone surrogate has no UTF-8 form; Go holds U+FFFD in its place.
            StringBuilder clean = new StringBuilder(s.length());
            s.codePoints().forEach(cp -> clean.appendCodePoint(cp >= 0xD800 && cp <= 0xDFFF ? 0xFFFD : cp));
            StringBuilder out = new StringBuilder(clean.length());
            for (byte b : clean.toString().getBytes(StandardCharsets.UTF_8)) {
                char c = (char) (b & 0xFF);
                if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || "-_.~".indexOf(c) >= 0) {
                    out.append(c);
                } else if (c == ' ') {
                    out.append('+');
                } else {
                    out.append('%').append(String.format("%02X", b & 0xFF));
                }
            }
            return out.toString();
        }
    }

    /** One Signature Version 4 signature: the headers to send and the steps behind them. */
    record SigV4(Map<String, String> headers, String canonicalRequest, String stringToSign, String signature) {
        /** Never prints the headers: they can hold the session token. */
        @Override
        public String toString() {
            return "SigV4[]";
        }
    }

    private static final DateTimeFormatter AMZ_DATE =
            DateTimeFormatter.ofPattern("yyyyMMdd'T'HHmmss'Z'").withZone(ZoneOffset.UTC);

    /**
     * Signs a request. Only host, content-type, x-amz-date and x-amz-security-token are signed, and only when
     * present. {@code contentType} may be null. The returned headers leave out Host, which the HTTP client writes.
     */
    static SigV4 sign(String method, URI url, String contentType, byte[] body, String service, Config.Aws aws,
                      Instant time) {
        String amzDate = AMZ_DATE.format(time);
        String day = amzDate.substring(0, 8);
        Map<String, String> headers = new LinkedHashMap<>();
        if (contentType != null) {
            headers.put("Content-Type", contentType);
        }
        headers.put("X-Amz-Date", amzDate);
        if (!aws.sessionToken().isEmpty()) {
            headers.put("X-Amz-Security-Token", aws.sessionToken());
        }

        Map<String, String> signedHeaders = new TreeMap<>();
        headers.forEach((k, v) -> signedHeaders.put(k.toLowerCase(java.util.Locale.ROOT), v.strip()));
        int port = url.getPort();
        boolean defaultPort = port == -1 || port == ("https".equalsIgnoreCase(url.getScheme()) ? 443 : 80);
        signedHeaders.put("host", defaultPort ? url.getHost() : url.getHost() + ":" + port);
        StringBuilder canonicalHeaders = new StringBuilder();
        signedHeaders.forEach((k, v) -> canonicalHeaders.append(k).append(':').append(v).append('\n'));
        String names = String.join(";", signedHeaders.keySet());

        String path = url.getRawPath() == null || url.getRawPath().isEmpty() ? "/" : url.getRawPath();
        String query = url.getRawQuery() == null ? "" : url.getRawQuery();
        String canonical = String.join("\n", method, path, query, canonicalHeaders, names, sha256Hex(body));

        String scope = day + "/" + aws.region() + "/" + service + "/aws4_request";
        String toSign = "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n"
                + sha256Hex(canonical.getBytes(StandardCharsets.UTF_8));

        byte[] key = hmac(("AWS4" + aws.secretAccessKey()).getBytes(StandardCharsets.UTF_8), day);
        key = hmac(key, aws.region());
        key = hmac(key, service);
        key = hmac(key, "aws4_request");
        String signature = HexFormat.of().formatHex(hmac(key, toSign));

        headers.put("Authorization", "AWS4-HMAC-SHA256 Credential=" + aws.accessKeyId() + "/" + scope
                + ", SignedHeaders=" + names + ", Signature=" + signature);
        return new SigV4(headers, canonical, toSign, signature);
    }

    private static String sha256Hex(byte[] data) {
        try {
            return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(data));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException("SHA-256 is not available", e);
        }
    }

    private static byte[] hmac(byte[] key, String data) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(key, "HmacSHA256"));
            return mac.doFinal(data.getBytes(StandardCharsets.UTF_8));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException("HMAC-SHA256 is not available", e);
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
