package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Channels;
import com.agentpulse.notification.application.Delivery;
import com.agentpulse.notification.application.Ports.Mailer;
import com.agentpulse.notification.application.Ports.Notification;
import com.agentpulse.notification.application.Ports.NotificationProvider;
import com.agentpulse.notification.application.Ports.PortException;
import com.agentpulse.notification.application.Ports.SmsGateway;
import com.agentpulse.notification.application.Sms;
import com.agentpulse.notification.application.Targets;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.mail.Authenticator;
import jakarta.mail.Message;
import jakarta.mail.MessagingException;
import jakarta.mail.PasswordAuthentication;
import jakarta.mail.Session;
import jakarta.mail.Transport;
import jakarta.mail.internet.InternetAddress;
import jakarta.mail.internet.MimeMessage;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.ByteBuffer;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Flow;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.regex.Pattern;

/**
 * The delivery providers behind {@link NotificationProvider}. Each sends to the targets the notification carries
 * and does nothing when it carries none for its channel. Nothing outside this class knows how they send.
 */
public final class Providers {
    private static final Logger LOG = LoggerFactory.getLogger(Providers.class);
    private static final Duration TIMEOUT = Duration.ofSeconds(10);
    private static final ObjectMapper JSON = new ObjectMapper();
    private static final String NOVU_TRIGGER_PATH = "/v1/events/trigger";
    private static final int MAX_NOVU_REPLY = 64 * 1024;
    /** The shape of a Novu trigger status. Only a reply value of this shape goes into an error. */
    private static final Pattern NOVU_STATUS = Pattern.compile("[a-z_]{1,64}");
    private static final Pattern ADDRESS = Pattern.compile("[^\\s<>\"'(),;:\\[\\]]+@[^\\s<>\"'(),;:\\[\\]]+");

    private Providers() {}

    /** A provider that owns threads and must be closed. */
    public interface FanOut extends NotificationProvider, AutoCloseable {
        @Override
        void close();
    }

    /** Settings for the SMTP provider. */
    public record Smtp(String host, int port, String username, String password, String sender, boolean requireStartTls) {}

    private static boolean isBlank(String value) {
        return value == null || value.isEmpty();
    }

    /**
     * Account mail through the email provider: one plain-text message to one address. It is not an event and has
     * no agent. It never goes through the pipeline, the queue or a budget.
     */
    public static Mailer accountMailer(NotificationProvider email) {
        return (to, subject, text) -> email.send(new Notification(subject, text, "", "", "",
                new Targets(List.of(to), null, null, null)));
    }

    /** Sends the notification by email to its email targets. A no-op without recipients. */
    public static NotificationProvider email(Smtp smtp) {
        return new NotificationProvider() {
            @Override
            public void send(Notification n) {
                if (n.targets().email().isEmpty()) {
                    return;
                }
                Properties props = new Properties();
                props.put("mail.smtp.host", smtp.host());
                props.put("mail.smtp.port", String.valueOf(smtp.port()));
                props.put("mail.smtp.auth", String.valueOf(!smtp.username().isEmpty()));
                props.put("mail.smtp.starttls.enable", "true");
                props.put("mail.smtp.starttls.required", String.valueOf(smtp.requireStartTls()));
                props.put("mail.smtp.connectiontimeout", String.valueOf(TIMEOUT.toMillis()));
                props.put("mail.smtp.timeout", String.valueOf(TIMEOUT.toMillis()));
                Session session = Session.getInstance(props, new Authenticator() {
                    @Override
                    protected PasswordAuthentication getPasswordAuthentication() {
                        return new PasswordAuthentication(smtp.username(), smtp.password());
                    }
                });
                try {
                    MimeMessage message = new MimeMessage(session);
                    message.setFrom(new InternetAddress(smtp.sender()));
                    for (String recipient : n.targets().email()) {
                        message.addRecipient(Message.RecipientType.TO, new InternetAddress(recipient, false));
                    }
                    message.setSubject(oneLine(n.title()));
                    // Account mail has no agent. Thus it gets no agent footer, as in Go.
                    boolean noAgent = isBlank(n.agentName()) && isBlank(n.agentOwner()) && isBlank(n.agentGroup());
                    message.setText(noAgent ? n.message() : n.message() + "\r\n\r\nAgent: " + n.agentName()
                            + "\r\nOwner: " + n.agentOwner() + "\r\nGroup: " + n.agentGroup());
                    Transport.send(message);
                } catch (MessagingException e) {
                    // A mail error can quote a recipient, and addresses are never logged. The cause is dropped too.
                    throw new PortException("send email: " + maskAddresses(e.getMessage(), smtp.sender(),
                            n.targets().email()), null);
                }
            }

            @Override
            public String name() {
                return "email";
            }
        };
    }

    /**
     * Email through Novu's trigger API: one trigger per email recipient, a no-op without recipients. Every recipient
     * is tried. A 429, a 5xx or a network failure can be retried; any other non-2xx reply, redirects included
     * (never followed: one could carry the key), is permanent. A 2xx reply counts only when its body says that the
     * trigger is acknowledged and "processed"; otherwise it can be retried. No error names the key or the address,
     * and from the reply it takes only the status word.
     */
    public static NotificationProvider novu(String apiUrl, String apiKey, String workflow) {
        return novu(apiUrl, apiKey, workflow, TIMEOUT);
    }

    static NotificationProvider novu(String apiUrl, String apiKey, String workflow, Duration timeout) {
        HttpClient client = HttpClient.newBuilder().connectTimeout(timeout).followRedirects(HttpClient.Redirect.NEVER).build();
        String endpoint = apiUrl.replaceAll("/+$", "") + NOVU_TRIGGER_PATH;
        return new NotificationProvider() {
            @Override
            public void send(Notification n) {
                List<RuntimeException> failures = new ArrayList<>();
                for (String recipient : n.targets().email()) {
                    try {
                        trigger(recipient, n);
                    } catch (RuntimeException e) {
                        failures.add(e);
                    }
                }
                throwJoined(failures);
            }

            private void trigger(String recipient, Notification n) {
                HttpRequest request;
                try {
                    String body = JSON.writeValueAsString(Map.of(
                            "name", workflow,
                            "to", Map.of("subscriberId", recipient, "email", recipient),
                            "payload", Map.of("title", text(n.title()), "message", text(n.message()),
                                    "agent", text(n.agentName()), "group", text(n.agentGroup()))));
                    request = HttpRequest.newBuilder(URI.create(endpoint)).timeout(timeout)
                            .header("Content-Type", "application/json")
                            .header("Authorization", "ApiKey " + apiKey)
                            .POST(HttpRequest.BodyPublishers.ofString(body)).build();
                } catch (JsonProcessingException | IllegalArgumentException e) {
                    // The cause is dropped on purpose: a rejected header value is quoted in it, and it holds the key.
                    throw new PortException("novu could not be reached", null);
                }
                Reply reply = post(client, request, timeout);
                int status = reply.status();
                if (status / 100 == 2) {
                    checkNovuReply(reply.body());
                    return;
                }
                if (status == 429 || status >= 500) {
                    throw new PortException("novu is not accepting triggers right now (status " + status + ")", null);
                }
                throw new Delivery.PermanentException("novu refused the trigger (status " + status + ")");
            }

            @Override
            public String name() {
                return "novu";
            }
        };
    }

    /**
     * Novu answers 2xx also when it does not run the workflow, so the trigger counts only when it is acknowledged
     * and its status is "processed", as in Go. The failure is not permanent: nothing was sent, and the operator
     * can correct the workflow.
     */
    private static void checkNovuReply(byte[] body) {
        String status = "unknown";
        try {
            JsonNode data = JSON.reader().with(DeserializationFeature.FAIL_ON_TRAILING_TOKENS).readTree(body)
                    .path("data");
            JsonNode acknowledged = data.path("acknowledged");
            if (acknowledged.isBoolean() || acknowledged.isMissingNode() || acknowledged.isNull()) {
                String word = data.path("status").isTextual() ? data.path("status").asText() : "";
                if (acknowledged.asBoolean() && word.equals("processed")) {
                    return;
                }
                if (NOVU_STATUS.matcher(word).matches()) {
                    status = word;
                }
            }
        } catch (IOException notJson) {
            // The status stays "unknown". The parser error quotes the reply, so it is dropped.
        }
        throw new PortException("novu did not process the trigger (status " + status + ")", null);
    }

    /** A reply status and the first {@code MAX_NOVU_REPLY} bytes of the body that arrived in time. */
    private record Reply(int status, byte[] body) {}

    /**
     * Sends the request and returns the reply. The timeout covers the whole exchange, the reply body included;
     * once a status has arrived it is returned, whatever happens to the body.
     */
    private static Reply post(HttpClient client, HttpRequest request, Duration timeout) {
        AtomicInteger status = new AtomicInteger();
        ByteArrayOutputStream body = new ByteArrayOutputStream();
        CompletableFuture<HttpResponse<Void>> reply = client.sendAsync(request, info -> {
            status.set(info.statusCode());
            return keepAtMost(body, MAX_NOVU_REPLY);
        });
        try {
            reply.get(timeout.toMillis(), TimeUnit.MILLISECONDS);
        } catch (ExecutionException | TimeoutException e) {
            reply.cancel(true);
        } catch (InterruptedException e) {
            reply.cancel(true);
            Thread.currentThread().interrupt();
        }
        if (status.get() == 0) {
            throw new PortException("novu could not be reached", null);
        }
        return new Reply(status.get(), body.toByteArray());
    }

    /** Copies a reply body into {@code kept} up to {@code max} bytes, and stops reading once it passes that. */
    private static HttpResponse.BodySubscriber<Void> keepAtMost(ByteArrayOutputStream kept, int max) {
        CompletableFuture<Void> done = new CompletableFuture<>();
        return new HttpResponse.BodySubscriber<>() {
            private Flow.Subscription subscription;
            private long read;

            @Override
            public CompletionStage<Void> getBody() {
                return done;
            }

            @Override
            public void onSubscribe(Flow.Subscription s) {
                subscription = s;
                s.request(1);
            }

            @Override
            public void onNext(List<ByteBuffer> buffers) {
                for (ByteBuffer b : buffers) {
                    read += b.remaining();
                    byte[] chunk = new byte[Math.min(b.remaining(), max - kept.size())];
                    b.get(chunk);
                    kept.writeBytes(chunk);
                }
                if (read > max) {
                    subscription.cancel();
                    done.complete(null);
                } else {
                    subscription.request(1);
                }
            }

            @Override
            public void onError(Throwable t) {
                done.completeExceptionally(t);
            }

            @Override
            public void onComplete() {
                done.complete(null);
            }
        };
    }

    /**
     * Uses {@code primary} and, only if it fails, {@code fallback}. If the primary fails for some recipients only,
     * the fallback sends to all of them, so a recipient that the primary accepted can get a second message. No alert
     * is lost. It fails only when both fail, and that failure is permanent only when both are.
     */
    public static NotificationProvider fallback(NotificationProvider primary, NotificationProvider fallback) {
        return new NotificationProvider() {
            @Override
            public void send(Notification n) {
                try {
                    primary.send(n);
                } catch (RuntimeException first) {
                    if (Thread.currentThread().isInterrupted()) {
                        throw first;
                    }
                    LOG.warn("primary provider failed; using the fallback provider={} error={}", primary.name(),
                            Delivery.redact(first.getMessage()));
                    try {
                        fallback.send(n);
                    } catch (RuntimeException second) {
                        throwJoined(List.of(first, second));
                    }
                }
            }

            @Override
            public String name() {
                return primary.name() + ">" + fallback.name();
            }
        };
    }

    /**
     * Throws the failures as one, a line each; nothing when there are none. One email job carries every recipient
     * and both providers, so while any failure can still be fixed by a retry, the joined one is not permanent.
     */
    private static void throwJoined(List<RuntimeException> failures) {
        if (failures.isEmpty()) {
            return;
        }
        String message = String.join("\n", failures.stream().map(RuntimeException::getMessage).toList());
        if (failures.stream().allMatch(e -> e instanceof Delivery.PermanentException)) {
            throw new Delivery.PermanentException(message);
        }
        throw new PortException(message, null);
    }

    /**
     * Posts {@code {"text": ...}} to every Slack and Teams webhook URL on the notification. A failing URL does not
     * stop the others. Redirects are never followed (they could point at a host the allow-list never saw). With
     * {@code blockPrivate}, a URL whose host resolves to a loopback, private or link-local address is refused, and
     * the connection goes to the address that was checked ({@link PinnedWebhookPoster}).
     */
    public static NotificationProvider webhook(boolean blockPrivate) {
        return webhook(new PinnedWebhookPoster(blockPrivate, TIMEOUT));
    }

    /** {@link #webhook(boolean)} with a given poster. */
    public static NotificationProvider webhook(PinnedWebhookPoster poster) {
        return new NotificationProvider() {
            @Override
            public void send(Notification n) {
                List<String> urls = new ArrayList<>(n.targets().slack());
                urls.addAll(n.targets().teams());
                if (urls.isEmpty()) {
                    return;
                }
                String body;
                try {
                    body = JSON.writeValueAsString(Map.of("text", n.message() + "\n\nAgent: " + n.agentName()
                            + "\nGroup: " + n.agentGroup()));
                } catch (JsonProcessingException e) {
                    throw new PortException("encode webhook message", e);
                }
                List<String> failures = new ArrayList<>();
                for (String url : urls) {
                    try {
                        poster.post(url, body);
                    } catch (RuntimeException e) {
                        failures.add(e.getMessage());
                    }
                }
                if (!failures.isEmpty()) {
                    throw new PortException(String.join("; ", failures), null);
                }
            }

            @Override
            public String name() {
                return "webhook";
            }
        };
    }

    /**
     * Texts every number on the notification through the gateway; a no-op without numbers. A number that is not
     * E.164 is a permanent failure (nothing is sent, so retrying cannot help). Failures to send are joined, and the
     * remaining numbers are still tried.
     */
    public static NotificationProvider sms(SmsGateway gateway) {
        return new NotificationProvider() {
            @Override
            public void send(Notification n) {
                List<String> numbers = n.targets().sms();
                if (numbers.isEmpty()) {
                    return;
                }
                for (String to : numbers) {
                    if (!Sms.validNumber(to)) {
                        throw new Delivery.PermanentException("sms number must be E.164, for example +14155550100");
                    }
                }
                String text = Sms.text(n.title(), n.message());
                List<String> failures = new ArrayList<>();
                for (String to : numbers) {
                    try {
                        gateway.send(to, text);
                    } catch (Delivery.PermanentException e) {
                        throw e;
                    } catch (RuntimeException e) {
                        failures.add(e.getMessage());
                    }
                }
                if (!failures.isEmpty()) {
                    // One line per number, as Go's errors.Join writes them.
                    throw new PortException(String.join("\n", failures), null);
                }
            }

            @Override
            public String name() {
                return "sms";
            }
        };
    }

    /**
     * Sends through every provider at once and waits for all of them, so a slow or hanging channel cannot hold back
     * a critical Slack alert, and a broken email channel cannot stop it either. It then fails if any failed (the
     * failures are joined in provider order), exactly as the Go service's multi-provider does, so the caller never
     * records a delivery that only partly happened. Each provider keeps its own timeout. Closing it releases the
     * sending threads.
     */
    public static FanOut all(List<NotificationProvider> providers) {
        // Never a fixed pool: /notify and critical events share it, so a send queued behind a hanging provider would
        // delay a later critical alert. Senders wait for their sends, which bounds the threads at the number of
        // concurrent senders (HTTP threads) times the number of providers.
        ExecutorService pool = Executors.newCachedThreadPool(r -> {
            Thread t = new Thread(r, "provider-fan-out");
            t.setDaemon(true);
            return t;
        });
        return new FanOut() {
            @Override
            public void close() {
                pool.shutdown();
            }

            @Override
            public void send(Notification n) {
                List<Future<String>> results = new ArrayList<>();
                for (NotificationProvider p : providers) {
                    results.add(pool.submit(() -> {
                        try {
                            p.send(n);
                            return null;
                        } catch (RuntimeException e) {
                            LOG.warn("channel failed channel={} error={}", p.name(), Delivery.redact(e.getMessage()));
                            return p.name() + ": " + e.getMessage();
                        }
                    }));
                }
                List<String> failures = new ArrayList<>();
                for (int i = 0; i < results.size(); i++) {
                    try {
                        String failure = results.get(i).get();
                        if (failure != null) {
                            failures.add(failure);
                        }
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                        failures.add(providers.get(i).name() + ": interrupted");
                    } catch (ExecutionException e) {
                        failures.add(providers.get(i).name() + ": " + e.getCause());
                    }
                }
                if (!failures.isEmpty()) {
                    throw new PortException(String.join("; ", failures), null);
                }
            }

            @Override
            public String name() {
                return String.join("+", providers.stream().map(NotificationProvider::name).toList());
            }
        };
    }

    private static String text(String s) {
        return s == null ? "" : s;
    }

    /** A mail error with every address masked: the ones in use, then anything else that looks like one. */
    static String maskAddresses(String error, String sender, List<String> recipients) {
        String out = text(error);
        List<String> known = new ArrayList<>(recipients);
        known.add(sender);
        // Longest first, so bob@x.com never half masks jimbob@x.com.
        known.sort(java.util.Comparator.comparingInt(String::length).reversed());
        for (String address : known) {
            if (!address.isEmpty()) {
                out = out.replace(address, Channels.maskEmail(address));
            }
        }
        return ADDRESS.matcher(out).replaceAll(m -> java.util.regex.Matcher.quoteReplacement(
                m.group().contains("***@") ? m.group() : Channels.maskEmail(m.group())));
    }

    private static String oneLine(String s) {
        return s.replace('\r', ' ').replace('\n', ' ');
    }
}
