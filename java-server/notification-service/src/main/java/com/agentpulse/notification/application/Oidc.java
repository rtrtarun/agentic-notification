package com.agentpulse.notification.application;

import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;

import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import java.io.IOException;
import java.math.BigInteger;
import java.net.InetAddress;
import java.net.URI;
import java.net.URLEncoder;
import java.net.UnknownHostException;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.KeyFactory;
import java.security.MessageDigest;
import java.security.PublicKey;
import java.security.Signature;
import java.security.spec.RSAPublicKeySpec;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.Base64;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.Semaphore;

/**
 * The OpenID Connect authorization-code flow with PKCE and nonce, and the ID token checks. It is a port of the Go
 * service ({@code pkg/auth/oidc.go}), and the sealed transaction cookie has the same format, so a sign-in that starts
 * on one service can finish on the other. Only RS256 tokens are accepted.
 */
public final class Oidc {
    /** The requests this flow makes to the provider. */
    public interface Http {
        Reply get(String url) throws IOException;

        Reply postForm(String url, Map<String, String> form) throws IOException;

        record Reply(int status, byte[] body) {}
    }

    /** The provider settings. {@link #toString} never holds the client secret. */
    public record Settings(String name, String issuer, String clientId, String clientSecret, String redirectUrl) {
        @Override
        public String toString() {
            return "Settings[issuer=" + issuer + "]";
        }
    }

    /** What must survive the round trip to the provider. It is kept in a signed cookie. */
    public record Transaction(String state, String nonce, String verifier, long expires) {}

    /** The address to send the browser to, and the transaction to remember. */
    public record Start(String url, Transaction transaction) {}

    /**
     * The verified identity claims that the service uses. {@code emailVerified} is true only when the ID token has
     * the boolean {@code email_verified == true} and an {@code email} claim.
     */
    public record Claims(String issuer, String subject, String email, boolean emailVerified, String name) {}

    /** A sign-in that is refused. Messages are safe to log, not to show to a person. */
    public static class OidcException extends RuntimeException {
        OidcException(String message) {
            super(message);
        }
    }

    /** {@link #MAX_CONCURRENT} sign-ins already wait for the provider. */
    public static final class BusyException extends OidcException {
        BusyException() {
            super("too many sign-ins wait for the identity provider");
        }
    }

    private static final String STATE_REFUSED = "sign-in session expired or was tampered with";
    private static final String TOKEN_REFUSED = "identity token rejected";
    private static final String SCOPES = "openid email profile";
    private static final String DEFAULT_NAME = "Single sign-on";
    private static final Duration TRANSACTION_LIFE = Duration.ofMinutes(10);
    private static final Duration CLOCK_LEEWAY = Duration.ofMinutes(1);
    private static final Duration KEY_REFETCH_GAP = Duration.ofMinutes(1);
    private static final int MIN_KEY_BITS = 1024;
    /**
     * How many sign-ins can wait for the provider at the same time. The HTTP server has a fixed set of threads, and a
     * slow provider must not use all of them: critical events need them.
     */
    static final int MAX_CONCURRENT = 4;

    private static final ObjectMapper JSON = new ObjectMapper()
            .configure(DeserializationFeature.FAIL_ON_TRAILING_TOKENS, true);

    private record Discovery(String issuer, String authorizationEndpoint, String tokenEndpoint, String jwksUri) {}

    private final Settings settings;
    private final Http http;
    private final Clock clock;
    private final boolean loopback;
    private final Semaphore calls = new Semaphore(MAX_CONCURRENT);

    // Read without the lock, so a start with a cached document never waits for a fetch.
    private volatile Discovery discovery;
    private Map<String, PublicKey> keys = new HashMap<>();
    private Instant keysAt = Instant.EPOCH;

    private Oidc(Settings settings, Http http, Clock clock, boolean loopback) {
        this.loopback = loopback;
        this.settings = settings;
        this.http = http;
        this.clock = clock;
    }

    /** Checks the settings. Nothing is fetched until first use. The issuer must be an https address. */
    public static Oidc create(Settings settings, Http http, Clock clock) {
        return create(settings, http, clock, false);
    }

    /** For tests only: also accepts an http issuer on the loopback interface. No setting reaches this method. */
    public static Oidc createForLoopbackTests(Settings settings, Http http, Clock clock) {
        return create(settings, http, clock, true);
    }

    private static Oidc create(Settings s, Http http, Clock clock, boolean loopback) {
        if (!secureAddress(s.issuer(), loopback)) {
            throw new IllegalArgumentException("oidc issuer must be an https address");
        }
        if (s.clientId().isEmpty() || s.clientSecret().isEmpty() || s.redirectUrl().isEmpty()) {
            throw new IllegalArgumentException("oidc needs a client id, client secret and redirect url");
        }
        String name = s.name().isEmpty() ? DEFAULT_NAME : s.name();
        return new Oidc(new Settings(name, s.issuer(), s.clientId(), s.clientSecret(), s.redirectUrl()), http, clock, loopback);
    }

    /** Whether the address is https with a host, or (only when {@code loopback}) http on the loopback interface. */
    public static boolean secureAddress(String raw, boolean loopback) {
        try {
            URI uri = URI.create(raw);
            if (uri.getHost() == null) {
                return false;
            }
            if ("https".equalsIgnoreCase(uri.getScheme())) {
                return true;
            }
            return loopback && "http".equalsIgnoreCase(uri.getScheme())
                    && InetAddress.getByName(uri.getHost()).isLoopbackAddress();
        } catch (IllegalArgumentException | UnknownHostException e) {
            return false;
        }
    }

    /** The issuer of a Microsoft Entra ID tenant, as in Go. */
    public static String entraIssuer(String tenant) {
        return "https://login.microsoftonline.com/" + encode(tenant).replace("+", "%20") + "/v2.0";
    }

    /** The label for the sign-in button. */
    public String name() {
        return settings.name();
    }

    /**
     * Starts a sign-in. It takes a waiting place only when it must fetch the discovery document, because only
     * then does it call the provider.
     */
    public Start begin() {
        if (discovery != null) {
            return begin(discovery);
        }
        return guarded(() -> begin(discover()));
    }

    private Start begin(Discovery d) {
        String state = Accounts.randomToken();
        String nonce = Accounts.randomToken();
        String verifier = Accounts.randomToken();
        Map<String, String> q = new TreeMap<>(); // sorted, as Go's url.Values.Encode sorts
        q.put("response_type", "code");
        q.put("client_id", settings.clientId());
        q.put("redirect_uri", settings.redirectUrl());
        q.put("scope", SCOPES);
        q.put("state", state);
        q.put("nonce", nonce);
        q.put("code_challenge", base64(sha256(verifier.getBytes(StandardCharsets.US_ASCII))));
        q.put("code_challenge_method", "S256");
        Transaction tx = new Transaction(state, nonce, verifier,
                clock.instant().plus(TRANSACTION_LIFE).getEpochSecond());
        return new Start(d.authorizationEndpoint() + "?" + encodeForm(q), tx);
    }

    /** Finishes a sign-in: checks the state, trades the code for tokens and verifies the ID token. */
    public Claims complete(Transaction tx, String state, String code) {
        if (tx.state().isEmpty() || tx.expires() < clock.instant().getEpochSecond()
                || !same(tx.state(), state) || code == null || code.isEmpty()) {
            throw new OidcException(STATE_REFUSED);
        }
        return guarded(() -> {
            Discovery d = discover();
            Map<String, String> form = new LinkedHashMap<>();
            form.put("grant_type", "authorization_code");
            form.put("code", code);
            form.put("redirect_uri", settings.redirectUrl());
            form.put("client_id", settings.clientId());
            form.put("client_secret", settings.clientSecret());
            form.put("code_verifier", tx.verifier());
            Http.Reply reply;
            try {
                reply = http.postForm(d.tokenEndpoint(), form);
            } catch (IOException e) {
                throw new OidcException("identity provider token request failed");
            }
            if (reply.status() != 200) {
                throw new OidcException("identity provider token request returned status " + reply.status());
            }
            String idToken = text(object(reply.body()), "id_token");
            if (idToken.isEmpty()) {
                throw new OidcException(TOKEN_REFUSED);
            }
            return verify(idToken, tx.nonce());
        });
    }

    private interface Call<T> {
        T run();
    }

    private <T> T guarded(Call<T> call) {
        if (!calls.tryAcquire()) {
            throw new BusyException();
        }
        try {
            return call.run();
        } finally {
            calls.release();
        }
    }

    Claims verify(String raw, String nonce) {
        String[] parts = raw.split("\\.", -1);
        if (parts.length != 3) {
            throw new OidcException(TOKEN_REFUSED);
        }
        byte[] head = decode(parts[0]);
        byte[] body = decode(parts[1]);
        byte[] signature = decode(parts[2]);
        JsonNode header = object(head);
        if (!"RS256".equals(text(header, "alg"))) { // never "none", never HMAC
            throw new OidcException(TOKEN_REFUSED);
        }
        PublicKey key = key(text(header, "kid"));
        if (!signed(key, parts[0] + "." + parts[1], signature)) {
            throw new OidcException(TOKEN_REFUSED);
        }

        JsonNode c = object(body);
        String issuer = text(c, "iss");
        double expires = number(c, "exp");
        double notBefore = number(c, "nbf");
        String gotNonce = text(c, "nonce");
        Instant now = clock.instant();
        if (!issuer.equals(discover().issuer()) || !issuer.equals(settings.issuer())) {
            throw new OidcException(TOKEN_REFUSED + ": wrong issuer");
        }
        if (!audienceHas(c.get("aud"), settings.clientId())) {
            throw new OidcException(TOKEN_REFUSED + ": wrong audience");
        }
        if (expires == 0 || now.isAfter(Instant.ofEpochSecond(seconds(expires)).plus(CLOCK_LEEWAY))) {
            throw new OidcException(TOKEN_REFUSED + ": expired");
        }
        if (notBefore != 0 && now.plus(CLOCK_LEEWAY).isBefore(Instant.ofEpochSecond(seconds(notBefore)))) {
            throw new OidcException(TOKEN_REFUSED + ": not yet valid");
        }
        if (nonce == null || nonce.isEmpty() || !same(gotNonce, nonce)) {
            throw new OidcException(TOKEN_REFUSED + ": wrong nonce");
        }
        // Entra ID's stable per-tenant object id; the subject is only unique per application.
        String oid = text(c, "oid");
        String subject = oid.isEmpty() ? text(c, "sub") : oid;
        String email = text(c, "email");
        // Only a JSON boolean counts. email_verified speaks about the email claim, never about preferred_username.
        JsonNode claim = c.get("email_verified");
        boolean emailVerified = claim != null && claim.isBoolean() && claim.booleanValue() && !email.isEmpty();
        String username = text(c, "preferred_username");
        String name = text(c, "name");
        if (email.isEmpty() && username.contains("@")) {
            email = username;
        }
        if (subject.isEmpty()) {
            throw new OidcException(TOKEN_REFUSED + ": no subject");
        }
        return new Claims(issuer, subject, email, emailVerified, name);
    }

    /** Keeps a far-future or far-past time inside the range that {@link Instant} can hold. */
    private static long seconds(double value) {
        long limit = 100_000_000_000L;
        return Math.max(-limit, Math.min(limit, (long) value));
    }

    private static boolean signed(PublicKey key, String payload, byte[] signature) {
        try {
            Signature rsa = Signature.getInstance("SHA256withRSA");
            rsa.initVerify(key);
            rsa.update(payload.getBytes(StandardCharsets.UTF_8));
            return rsa.verify(signature);
        } catch (GeneralSecurityException e) {
            return false; // a signature of the wrong length, or a key that cannot be used
        }
    }

    /** Accepts "aud" as a string or a list of strings. */
    private static boolean audienceHas(JsonNode aud, String want) {
        if (aud == null) {
            return false;
        }
        if (aud.isTextual()) {
            return aud.textValue().equals(want);
        }
        if (!aud.isArray()) {
            return false;
        }
        boolean found = false;
        for (JsonNode one : aud) {
            if (!one.isTextual()) {
                return false;
            }
            found = found || one.textValue().equals(want);
        }
        return found;
    }

    private synchronized Discovery discover() {
        if (discovery != null) {
            return discovery;
        }
        String base = settings.issuer().replaceAll("/+$", "");
        JsonNode d = fetch(base + "/.well-known/openid-configuration", "identity provider discovery failed");
        Discovery found = new Discovery(text(d, "issuer"), text(d, "authorization_endpoint"),
                text(d, "token_endpoint"), text(d, "jwks_uri"));
        if (!found.issuer().equals(settings.issuer()) || found.authorizationEndpoint().isEmpty()
                || found.tokenEndpoint().isEmpty() || found.jwksUri().isEmpty()) {
            throw new OidcException("identity provider discovery document does not match the configured issuer");
        }
        // The client secret goes to the token address, and the signing keys come from the key address.
        if (!secureAddress(found.tokenEndpoint(), loopback) || !secureAddress(found.jwksUri(), loopback)) {
            throw new OidcException("identity provider token and key addresses must be https");
        }
        discovery = found;
        return found;
    }

    /** The signing key for {@code kid}. An unknown id fetches the key set again, at most one time each minute. */
    private synchronized PublicKey key(String kid) {
        Discovery d = discover();
        PublicKey known = keys.get(kid);
        if (known != null) {
            return known;
        }
        Instant now = clock.instant();
        if (!keys.isEmpty() && Duration.between(keysAt, now).compareTo(KEY_REFETCH_GAP) < 0) {
            throw new OidcException(TOKEN_REFUSED);
        }
        JsonNode set = fetch(d.jwksUri(), "identity provider key fetch failed").path("keys");
        Map<String, PublicKey> fresh = new HashMap<>();
        for (JsonNode k : set) {
            PublicKey usable = rsaKey(k);
            if (usable != null) {
                fresh.put(k.path("kid").asText(""), usable);
            }
        }
        keys = fresh;
        keysAt = now;
        PublicKey found = fresh.get(kid);
        if (found == null) {
            throw new OidcException(TOKEN_REFUSED);
        }
        return found;
    }

    /** An RSA key from the JWK fields {@code n} and {@code e}, or null when the entry cannot be used. */
    private static PublicKey rsaKey(JsonNode k) {
        if (!"RSA".equals(k.path("kty").asText(""))) {
            return null;
        }
        try {
            byte[] n = decode(k.path("n").asText(""));
            byte[] e = decode(k.path("e").asText(""));
            BigInteger modulus = new BigInteger(1, n);
            if (e.length == 0 || e.length > 4 || modulus.bitLength() < MIN_KEY_BITS) {
                return null;
            }
            return KeyFactory.getInstance("RSA").generatePublic(new RSAPublicKeySpec(modulus, new BigInteger(1, e)));
        } catch (OidcException | GeneralSecurityException ex) {
            return null;
        }
    }

    private JsonNode fetch(String url, String what) {
        Http.Reply reply;
        try {
            reply = http.get(url);
        } catch (IOException e) {
            throw new OidcException(what + ": request failed");
        }
        if (reply.status() != 200) {
            throw new OidcException(what + ": status " + reply.status());
        }
        return object(reply.body());
    }

    // ---- the transaction cookie ----------------------------------------------------------------------------

    /** Signs a transaction for storage in a cookie: {@code base64url(JSON).base64url(HMAC-SHA256)}, as in Go. */
    public static String seal(byte[] secret, Transaction tx) {
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("s", tx.state());
        body.put("n", tx.nonce());
        body.put("v", tx.verifier());
        body.put("e", tx.expires());
        try {
            String payload = base64(JSON.writeValueAsBytes(body));
            return payload + "." + sign(secret, payload);
        } catch (JsonProcessingException e) {
            throw new IllegalStateException(e);
        }
    }

    /** Verifies and decodes a sealed transaction. */
    public static Transaction open(byte[] secret, String sealed) {
        int dot = sealed.indexOf('.');
        if (dot < 0 || !same(sealed.substring(dot + 1), sign(secret, sealed.substring(0, dot)))) {
            throw new OidcException(STATE_REFUSED);
        }
        try {
            JsonNode body = object(decode(sealed.substring(0, dot)));
            return new Transaction(text(body, "s"), text(body, "n"), text(body, "v"), (long) number(body, "e"));
        } catch (OidcException e) {
            throw new OidcException(STATE_REFUSED);
        }
    }

    private static String sign(byte[] secret, String payload) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(secret, "HmacSHA256"));
            return base64(mac.doFinal(payload.getBytes(StandardCharsets.UTF_8)));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }

    // ---- small helpers -------------------------------------------------------------------------------------

    private static JsonNode object(byte[] json) {
        try {
            JsonNode node = JSON.readTree(json);
            if (node != null && node.isObject()) {
                return node;
            }
        } catch (IOException e) {
            // refused below; the parser's message can quote the input, so it is not passed on
        }
        throw new OidcException(TOKEN_REFUSED);
    }

    /** A string field; empty when absent or null. Another type is refused, as Go's decoder refuses it. */
    private static String text(JsonNode node, String field) {
        JsonNode v = node.get(field);
        if (v == null || v.isNull()) {
            return "";
        }
        if (!v.isTextual()) {
            throw new OidcException(TOKEN_REFUSED);
        }
        return v.textValue();
    }

    /** A number field; zero when absent or null. Another type is refused. */
    private static double number(JsonNode node, String field) {
        JsonNode v = node.get(field);
        if (v == null || v.isNull()) {
            return 0;
        }
        if (!v.isNumber()) {
            throw new OidcException(TOKEN_REFUSED);
        }
        return v.doubleValue();
    }

    private static byte[] decode(String base64url) {
        if (base64url.indexOf('=') >= 0) { // the Go service accepts no padding
            throw new OidcException(TOKEN_REFUSED);
        }
        try {
            return Base64.getUrlDecoder().decode(base64url);
        } catch (IllegalArgumentException e) {
            throw new OidcException(TOKEN_REFUSED);
        }
    }

    private static String base64(byte[] bytes) {
        return Base64.getUrlEncoder().withoutPadding().encodeToString(bytes);
    }

    private static byte[] sha256(byte[] bytes) {
        try {
            return MessageDigest.getInstance("SHA-256").digest(bytes);
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }

    /** Constant-time comparison. */
    private static boolean same(String a, String b) {
        return b != null && MessageDigest.isEqual(a.getBytes(StandardCharsets.UTF_8), b.getBytes(StandardCharsets.UTF_8));
    }

    private static String encode(String value) {
        return URLEncoder.encode(value, StandardCharsets.UTF_8);
    }

    /** A form or query string in the order of the map. */
    public static String encodeForm(Map<String, String> fields) {
        return String.join("&", fields.entrySet().stream()
                .map(e -> encode(e.getKey()) + "=" + encode(e.getValue())).toList());
    }

    /**
     * What the HTTP layer needs around the flow: the cookie signing secret, where to send the browser back, and the
     * email domains for which a sign-in may create an account.
     */
    public record Policy(byte[] secret, String consoleUrl, List<String> allowedDomains) {
        @Override
        public String toString() {
            return "Policy[consoleUrl=" + consoleUrl + "]";
        }
    }
}
