package com.agentpulse.notification.application;

import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;

import java.io.IOException;
import java.math.BigInteger;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.Signature;
import java.security.interfaces.RSAPublicKey;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Base64;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * A minimal OpenID Connect provider that signs real RS256 tokens, as the Go tests' fake does. It answers in memory
 * as an {@link Oidc.Http}; an HTTP test serves the same answers on the loopback interface.
 */
public final class FakeIdp implements Oidc.Http {
    private static final ObjectMapper JSON = new ObjectMapper();
    /** Two keys for every test: making them is slow. */
    public static final KeyPair KEY = newKey(2048);
    public static final KeyPair OTHER_KEY = newKey(2048);

    public String issuer = "https://idp.test";
    public String kid = "k1";
    public int tokenStatus = 200;
    public int discoveryStatus = 200;
    public int keysStatus = 200;
    public boolean down;
    /** Claims that replace the defaults in the next token. */
    public final Map<String, Object> claims = new HashMap<>();
    /** Fields of the last token request. */
    public Map<String, String> form = Map.of();
    public int keyFetches;
    public final List<String> requests = new ArrayList<>();

    @Override
    public Reply get(String url) throws IOException {
        if (down) {
            throw new IOException("down");
        }
        requests.add(url);
        String path = URI.create(url).getPath();
        if (path.endsWith("/.well-known/openid-configuration")) {
            return new Reply(discoveryStatus, json(discovery()));
        }
        keyFetches++;
        return new Reply(keysStatus, json(keys()));
    }

    @Override
    public Reply postForm(String url, Map<String, String> fields) throws IOException {
        if (down) {
            throw new IOException("down");
        }
        requests.add(url);
        form = fields;
        return new Reply(tokenStatus, json(Map.of("id_token", token(claims))));
    }

    public Map<String, Object> discovery() {
        return Map.of("issuer", issuer, "authorization_endpoint", issuer + "/authorize",
                "token_endpoint", issuer + "/token", "jwks_uri", issuer + "/keys");
    }

    public Map<String, Object> keys() {
        RSAPublicKey key = (RSAPublicKey) KEY.getPublic();
        return Map.of("keys", List.of(
                Map.of("kty", "EC", "kid", "ignored"),
                Map.of("kty", "RSA", "kid", kid, "n", unsigned(key.getModulus()), "e", unsigned(key.getPublicExponent()))));
    }

    /** A valid token with these claims on top of the defaults. */
    public String token(Map<String, Object> overrides) {
        Map<String, Object> all = new LinkedHashMap<>(Map.of("iss", issuer, "aud", "client-1", "sub", "sub-1",
                "oid", "oid-1", "exp", Instant.now().getEpochSecond() + 3600, "email", "ann@corp.com", "name", "Ann"));
        all.put("email_verified", true);
        all.putAll(overrides);
        return sign(Map.of("alg", "RS256", "kid", kid, "typ", "JWT"), all, KEY);
    }

    public static String sign(Map<String, Object> header, Map<String, Object> claims, KeyPair key) {
        String signing = base64(json(header)) + "." + base64(json(claims));
        try {
            Signature rsa = Signature.getInstance("SHA256withRSA");
            rsa.initSign(key.getPrivate());
            rsa.update(signing.getBytes(StandardCharsets.UTF_8));
            return signing + "." + base64(rsa.sign());
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }

    public static String base64(byte[] bytes) {
        return Base64.getUrlEncoder().withoutPadding().encodeToString(bytes);
    }

    public static byte[] json(Object value) {
        try {
            return JSON.writeValueAsBytes(value);
        } catch (JsonProcessingException e) {
            throw new IllegalStateException(e);
        }
    }

    private static String unsigned(BigInteger value) {
        byte[] bytes = value.toByteArray();
        int from = bytes[0] == 0 ? 1 : 0;
        return base64(java.util.Arrays.copyOfRange(bytes, from, bytes.length));
    }

    private static KeyPair newKey(int bits) {
        try {
            KeyPairGenerator generator = KeyPairGenerator.getInstance("RSA");
            generator.initialize(bits);
            return generator.generateKeyPair();
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }
}
