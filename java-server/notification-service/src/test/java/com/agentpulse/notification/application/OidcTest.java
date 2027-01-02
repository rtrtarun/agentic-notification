package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Oidc.OidcException;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.net.URI;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneId;
import java.time.ZoneOffset;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** The flow and the token checks. The refusals are Go's cases ({@code pkg/auth/oidc_test.go}), one for one. */
class OidcTest {
    private static final Oidc.Settings SETTINGS =
            new Oidc.Settings("Microsoft", "https://idp.test", "client-1", "shh", "https://svc/cb");

    /** A clock that a test can move. */
    private static final class MovingClock extends Clock {
        Duration ahead = Duration.ZERO;

        @Override public ZoneId getZone() { return ZoneOffset.UTC; }
        @Override public Clock withZone(ZoneId zone) { return this; }
        @Override public Instant instant() { return Instant.now().plus(ahead); }
    }

    private final FakeIdp idp = new FakeIdp();
    private final MovingClock clock = new MovingClock();
    private final Oidc oidc = Oidc.create(SETTINGS, idp, clock);

    private static Map<String, String> query(String url) {
        Map<String, String> out = new HashMap<>();
        for (String pair : URI.create(url).getRawQuery().split("&")) {
            String[] kv = pair.split("=", 2);
            out.put(kv[0], URLDecoder.decode(kv[1], StandardCharsets.UTF_8));
        }
        return out;
    }

    /** Runs begin and complete as a browser round trip does. */
    private Oidc.Claims signIn(Map<String, Object> claims) {
        Oidc.Start start = oidc.begin();
        idp.claims.clear();
        idp.claims.put("nonce", start.transaction().nonce());
        idp.claims.putAll(claims);
        return oidc.complete(start.transaction(), start.transaction().state(), "the-code");
    }

    @Test
    void beginBuildsAPkceAuthorizationAddress() throws Exception {
        Oidc.Start start = oidc.begin();
        Map<String, String> q = query(start.url());
        assertTrue(start.url().startsWith("https://idp.test/authorize?"));
        assertEquals("code", q.get("response_type"));
        assertEquals("client-1", q.get("client_id"));
        assertEquals("https://svc/cb", q.get("redirect_uri"));
        assertEquals("openid email profile", q.get("scope"));
        assertEquals("S256", q.get("code_challenge_method"));
        assertEquals(start.transaction().state(), q.get("state"));
        assertEquals(start.transaction().nonce(), q.get("nonce"));
        byte[] challenge = MessageDigest.getInstance("SHA-256")
                .digest(start.transaction().verifier().getBytes(StandardCharsets.UTF_8));
        assertEquals(FakeIdp.base64(challenge), q.get("code_challenge"));
        assertFalse(start.url().contains("shh"), "the client secret never goes to the browser");
        assertFalse(start.url().contains(start.transaction().verifier()), "nor does the verifier");
    }

    @Test
    void completeVerifiesTheTokenAndReturnsTheClaims() {
        Oidc.Claims claims = signIn(Map.of());
        assertEquals(new Oidc.Claims("https://idp.test", "oid-1", "ann@corp.com", true, "Ann"), claims);
        assertEquals("the-code", idp.form.get("code"));
        assertEquals("shh", idp.form.get("client_secret"));
        assertEquals("authorization_code", idp.form.get("grant_type"));
        assertFalse(idp.form.get("code_verifier").isEmpty());
    }

    @Test
    void thePreferredUsernameIsUsedWhenThereIsNoEmailClaim() {
        Oidc.Claims claims = signIn(Map.of("email", "", "preferred_username", "bob@corp.com", "oid", ""));
        assertEquals("bob@corp.com", claims.email());
        assertEquals("sub-1", claims.subject());
    }

    @Test
    void emailVerifiedIsAStrictBoolean() {
        assertTrue(signIn(Map.of("email_verified", true)).emailVerified());
        for (Object other : new Object[] {false, "true", 1}) {
            assertFalse(signIn(Map.of("email_verified", other)).emailVerified(), String.valueOf(other));
        }
        Map<String, Object> missing = new HashMap<>();
        missing.put("email_verified", null);
        assertFalse(signIn(missing).emailVerified());
        // The claim says nothing about the user name that stands in for a missing email.
        assertFalse(signIn(Map.of("email", "", "preferred_username", "bob@corp.com")).emailVerified());
    }

    @Test
    void theTokenAndKeyAddressesMustBeHttps() {
        Oidc.Http plain = new Oidc.Http() {
            @Override public Reply get(String url) {
                Map<String, Object> d = new HashMap<>(idp.discovery());
                d.put("token_endpoint", "http://idp.test/token");
                return new Reply(200, FakeIdp.json(d));
            }

            @Override public Reply postForm(String url, Map<String, String> form) {
                throw new AssertionError("the client secret must not be sent");
            }
        };
        assertThrows(OidcException.class, Oidc.create(SETTINGS, plain, clock)::begin);
    }

    @Test
    void badClaimsAreRefused() {
        long now = Instant.now().getEpochSecond();
        Map<String, Map<String, Object>> cases = new HashMap<>();
        cases.put("wrong issuer", Map.of("iss", "https://evil.example"));
        cases.put("wrong audience", Map.of("aud", "someone-else"));
        cases.put("audience list without the client", Map.of("aud", List.of("x", "y")));
        cases.put("audience list with a number", Map.of("aud", List.of("client-1", 5)));
        cases.put("expired", Map.of("exp", now - 3600));
        cases.put("no expiry", Map.of("exp", 0));
        cases.put("expiry as text", Map.of("exp", "9999999999"));
        cases.put("not yet valid", Map.of("nbf", now + 3600));
        cases.put("wrong nonce", Map.of("nonce", "replayed"));
        cases.put("no subject", Map.of("sub", "", "oid", ""));
        cases.forEach((name, claims) -> assertThrows(OidcException.class, () -> signIn(claims), name));

        assertEquals("oid-1", signIn(Map.of("aud", List.of("x", "client-1"))).subject());
        assertEquals("oid-1", signIn(Map.of("exp", now - 30)).subject(), "one minute of clock difference is allowed");
    }

    @Test
    void signatureAndAlgorithmAttacksAreRefused() throws Exception {
        String nonce = oidc.begin().transaction().nonce();
        Map<String, Object> claims = Map.of("iss", "https://idp.test", "aud", "client-1", "sub", "s",
                "exp", Instant.now().getEpochSecond() + 3600, "nonce", nonce);
        String good = FakeIdp.sign(Map.of("alg", "RS256", "kid", "k1"), claims, FakeIdp.KEY);
        assertEquals("s", oidc.verify(good, nonce).subject());

        // HS256 with the public key as the HMAC secret: the classic confusion of the two algorithms.
        String hsInput = FakeIdp.base64(FakeIdp.json(Map.of("alg", "HS256", "kid", "k1"))) + "."
                + FakeIdp.base64(FakeIdp.json(claims));
        javax.crypto.Mac mac = javax.crypto.Mac.getInstance("HmacSHA256");
        mac.init(new javax.crypto.spec.SecretKeySpec(FakeIdp.KEY.getPublic().getEncoded(), "HmacSHA256"));
        String hs = hsInput + "." + FakeIdp.base64(mac.doFinal(hsInput.getBytes(StandardCharsets.UTF_8)));

        Map<String, String> tokens = new HashMap<>();
        tokens.put("signed by another key", FakeIdp.sign(Map.of("alg", "RS256", "kid", "k1"), claims, FakeIdp.OTHER_KEY));
        tokens.put("alg none", FakeIdp.base64(FakeIdp.json(Map.of("alg", "none", "kid", "k1"))) + "."
                + FakeIdp.base64(FakeIdp.json(claims)) + ".");
        tokens.put("HS256 signed with the public key", hs);
        tokens.put("RS256 signature under an HS256 header",
                FakeIdp.sign(Map.of("alg", "HS256", "kid", "k1"), claims, FakeIdp.KEY));
        tokens.put("unknown key id", FakeIdp.sign(Map.of("alg", "RS256", "kid", "nope"), claims, FakeIdp.KEY));
        tokens.put("changed claims", good.split("\\.")[0] + "." + FakeIdp.base64("{}".getBytes()) + "." + good.split("\\.")[2]);
        tokens.put("padded", good + "==");
        tokens.put("two parts", "a.b");
        tokens.put("four parts", good + ".x");
        tokens.put("empty", "");
        tokens.forEach((name, token) -> assertThrows(OidcException.class, () -> oidc.verify(token, nonce), name));
        assertThrows(OidcException.class, () -> oidc.verify(good, ""), "no nonce");
    }

    @Test
    void aBadStateOrAnExpiredTransactionIsRefused() {
        Oidc.Transaction tx = oidc.begin().transaction();
        assertThrows(OidcException.class, () -> oidc.complete(tx, "other-state", "code"));
        assertThrows(OidcException.class, () -> oidc.complete(tx, tx.state(), ""));
        assertThrows(OidcException.class, () -> oidc.complete(new Oidc.Transaction("", "", "", 0), "", "code"));
        Oidc.Transaction old = new Oidc.Transaction(tx.state(), tx.nonce(), tx.verifier(),
                Instant.now().getEpochSecond() - 60);
        assertThrows(OidcException.class, () -> oidc.complete(old, tx.state(), "code"));

        idp.tokenStatus = 400;
        OidcException refused = assertThrows(OidcException.class, () -> oidc.complete(tx, tx.state(), "code"));
        assertTrue(refused.getMessage().contains("400"));
    }

    @Test
    void signingKeysAreCachedAndAnUnknownIdFetchesThemAgainAtMostOnceAMinute() {
        signIn(Map.of());
        signIn(Map.of());
        assertEquals(1, idp.keyFetches);

        idp.kid = "rotated";
        clock.ahead = Duration.ofMinutes(2);
        signIn(Map.of());
        assertEquals(2, idp.keyFetches);

        idp.kid = "another";
        assertThrows(OidcException.class, () -> signIn(Map.of()));
        assertEquals(2, idp.keyFetches, "no second fetch directly after a fetch");
    }

    @Test
    void aProviderThatFailsIsRefusedAndAskedAgainLater() {
        idp.down = true;
        assertThrows(OidcException.class, oidc::begin);
        idp.down = false;
        idp.discoveryStatus = 500;
        assertThrows(OidcException.class, oidc::begin);
        idp.discoveryStatus = 200;
        Oidc.Transaction tx = oidc.begin().transaction();

        idp.down = true;
        assertThrows(OidcException.class, () -> oidc.complete(tx, tx.state(), "code"));
        idp.down = false;
        idp.keysStatus = 500;
        assertThrows(OidcException.class, () -> signIn(Map.of()));
    }

    @Test
    void theDiscoveryDocumentMustNameTheConfiguredIssuer() {
        idp.issuer = "https://someone-else";
        assertThrows(OidcException.class, oidc::begin);
    }

    @Test
    void settingsAreExamined() {
        for (Oidc.Settings bad : List.of(
                new Oidc.Settings("", "http://idp.test", "a", "b", "c"),
                new Oidc.Settings("", "http://127.0.0.1:9", "a", "b", "c"),
                new Oidc.Settings("", "", "a", "b", "c"),
                new Oidc.Settings("", "https://x", "", "b", "c"),
                new Oidc.Settings("", "https://x", "a", "", "c"),
                new Oidc.Settings("", "https://x", "a", "b", ""))) {
            assertThrows(IllegalArgumentException.class, () -> Oidc.create(bad, idp, clock), bad.toString());
        }
        assertEquals("Single sign-on",
                Oidc.create(new Oidc.Settings("", "https://x", "a", "b", "c"), idp, clock).name());
        assertEquals("https://login.microsoftonline.com/contoso.onmicrosoft.com/v2.0",
                Oidc.entraIssuer("contoso.onmicrosoft.com"));
        assertFalse(SETTINGS.toString().contains("shh"));
        assertTrue(Oidc.secureAddress("http://localhost:9", true));
        assertFalse(Oidc.secureAddress("http://idp.test.invalid", true));
        assertFalse(Oidc.secureAddress("not an address", true));
    }

    @Test
    void theTransactionCookieMatchesTheSharedFixtureAndIsTamperProof() throws Exception {
        JsonNode fixture = new ObjectMapper()
                .readTree(Files.readString(Path.of("../../docs/contract/providers/oidc-transaction.json")));
        byte[] secret = fixture.get("secret").asText().getBytes(StandardCharsets.UTF_8);
        JsonNode t = fixture.get("transaction");
        Oidc.Transaction tx = new Oidc.Transaction(t.get("state").asText(), t.get("nonce").asText(),
                t.get("verifier").asText(), t.get("expires").asLong());
        String sealed = fixture.get("sealed").asText();

        assertEquals(sealed, Oidc.seal(secret, tx), "Go makes the same value");
        assertEquals(tx, Oidc.open(secret, sealed), "a cookie that Go made opens here");
        String payload = sealed.substring(0, sealed.indexOf('.'));
        String signature = sealed.substring(sealed.indexOf('.') + 1);
        String forged = Oidc.seal("x".getBytes(), new Oidc.Transaction("x", "n", "v", 1)).split("\\.")[0];
        for (String bad : List.of(forged + "." + signature, payload, "", "!!." + signature)) {
            assertThrows(OidcException.class, () -> Oidc.open(secret, bad), bad);
        }
        assertThrows(OidcException.class, () -> Oidc.open("other".getBytes(), sealed));
    }

    @Test
    void aSlowProviderCannotHoldEveryServerThread() throws Exception {
        CountDownLatch asked = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        Oidc slow = Oidc.create(SETTINGS, new Oidc.Http() {
            @Override public Reply get(String url) throws IOException {
                asked.countDown();
                try {
                    release.await(10, TimeUnit.SECONDS);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                }
                return idp.get(url);
            }

            @Override public Reply postForm(String url, Map<String, String> form) throws IOException {
                return idp.postForm(url, form);
            }
        }, clock);
        List<Thread> waiting = new ArrayList<>();
        for (int i = 0; i < Oidc.MAX_CONCURRENT; i++) {
            Thread thread = new Thread(slow::begin);
            thread.start();
            waiting.add(thread);
        }
        assertTrue(asked.await(5, TimeUnit.SECONDS));
        for (Thread thread : waiting) {
            while (thread.getState() == Thread.State.NEW || thread.getState() == Thread.State.RUNNABLE) {
                Thread.onSpinWait();
            }
        }
        assertThrows(Oidc.BusyException.class, slow::begin, "one more sign-in is refused at once");
        release.countDown();
        for (Thread thread : waiting) {
            thread.join(5000);
        }
        slow.begin();
    }

    @Test
    void aStartWithACachedDiscoveryDocumentTakesNoPlaceButACallbackDoes() throws Exception {
        CountDownLatch release = new CountDownLatch(1);
        CountDownLatch asked = new CountDownLatch(Oidc.MAX_CONCURRENT);
        Oidc slow = Oidc.create(SETTINGS, new Oidc.Http() {
            @Override public Reply get(String url) throws IOException {
                return idp.get(url);
            }

            @Override public Reply postForm(String url, Map<String, String> form) throws IOException {
                asked.countDown();
                try {
                    release.await(10, TimeUnit.SECONDS);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                }
                throw new IOException("released");
            }
        }, clock);
        Oidc.Transaction tx = slow.begin().transaction(); // caches the discovery document
        List<Thread> waiting = new ArrayList<>();
        for (int i = 0; i < Oidc.MAX_CONCURRENT; i++) {
            Thread thread = new Thread(() -> {
                try {
                    slow.complete(tx, tx.state(), "code");
                } catch (OidcException ignored) {
                    // The provider call fails after the release.
                }
            });
            thread.start();
            waiting.add(thread);
        }
        assertTrue(asked.await(5, TimeUnit.SECONDS));
        assertThrows(Oidc.BusyException.class, () -> slow.complete(tx, tx.state(), "code"),
                "the fifth callback is refused at once");
        slow.begin(); // a start needs no place when the document is cached
        release.countDown();
        for (Thread thread : waiting) {
            thread.join(5000);
        }
    }
}
