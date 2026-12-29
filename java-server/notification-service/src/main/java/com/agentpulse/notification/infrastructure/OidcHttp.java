package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Oidc;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;

/**
 * Reaches the identity provider: discovery, keys and the token request. Only https addresses are accepted, redirects
 * are not followed, one exchange takes at most {@link #TIMEOUT} with its body, and at most {@link #MAX_BODY} bytes of
 * a body are kept.
 */
public final class OidcHttp implements Oidc.Http {
    static final Duration TIMEOUT = Duration.ofSeconds(10);
    static final int MAX_BODY = 1 << 20;

    private final HttpClient client = HttpClient.newBuilder()
            .connectTimeout(TIMEOUT)
            .followRedirects(HttpClient.Redirect.NEVER)
            .build();
    private final boolean allowLoopbackHttp;
    private final Duration timeout;

    /** {@code allowLoopbackHttp} is true only in tests; no setting turns it on. */
    public OidcHttp(boolean allowLoopbackHttp) {
        this(allowLoopbackHttp, TIMEOUT);
    }

    OidcHttp(boolean allowLoopbackHttp, Duration timeout) {
        this.allowLoopbackHttp = allowLoopbackHttp;
        this.timeout = timeout;
    }

    @Override
    public Reply get(String url) throws IOException {
        return send(request(url).GET().build());
    }

    @Override
    public Reply postForm(String url, Map<String, String> form) throws IOException {
        return send(request(url).header("Content-Type", "application/x-www-form-urlencoded")
                .POST(HttpRequest.BodyPublishers.ofString(Oidc.encodeForm(form))).build());
    }

    private HttpRequest.Builder request(String url) throws IOException {
        if (!Oidc.secureAddress(url, allowLoopbackHttp)) {
            throw new IOException("the identity provider address must be https");
        }
        return HttpRequest.newBuilder(URI.create(url)).timeout(timeout);
    }

    private Reply send(HttpRequest request) throws IOException {
        ByteArrayOutputStream body = new ByteArrayOutputStream();
        CompletableFuture<HttpResponse<Void>> pending = client.sendAsync(request,
                HttpResponse.BodyHandlers.ofByteArrayConsumer(chunk -> chunk.ifPresent(bytes ->
                        body.write(bytes, 0, Math.min(bytes.length, MAX_BODY - body.size())))));
        try {
            HttpResponse<Void> response = pending.get(timeout.toMillis(), TimeUnit.MILLISECONDS);
            return new Reply(response.statusCode(), body.toByteArray());
        } catch (TimeoutException e) {
            pending.cancel(true);
            throw new IOException("request timed out", e);
        } catch (ExecutionException e) {
            throw new IOException("request failed", e);
        } catch (InterruptedException e) {
            pending.cancel(true);
            Thread.currentThread().interrupt();
            throw new IOException("request interrupted", e);
        }
    }
}
