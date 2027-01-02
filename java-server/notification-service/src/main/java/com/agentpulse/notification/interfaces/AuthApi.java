package com.agentpulse.notification.interfaces;

import com.agentpulse.notification.application.Accounts;
import com.agentpulse.notification.application.Accounts.AccountException;
import com.agentpulse.notification.application.Accounts.User;
import com.agentpulse.notification.application.Oidc;
import com.fasterxml.jackson.databind.JsonNode;
import com.sun.net.httpserver.HttpExchange;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.io.IOException;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.TreeMap;

/**
 * Sign-in, self sign-up with admin approval, sessions and account management. Paths, status codes and bodies match
 * the Go service. There is no cross-origin (CORS) support in this service yet, so a console on another site cannot
 * use these endpoints from a browser; the Go service is what the console talks to.
 */
final class AuthApi {
    private static final Logger LOG = LoggerFactory.getLogger(AuthApi.class);
    static final String AUTH_PREFIX = "/api/auth";
    static final String USERS_PREFIX = "/api/users";
    static final String SESSION_COOKIE = ApiSupport.SESSION_COOKIE;
    private static final long LOGIN_RETRY_SECONDS = Duration.ofMinutes(15).toSeconds();
    private static final long SIGNUP_RETRY_SECONDS = Duration.ofHours(1).toSeconds();
    private static final String OIDC_PREFIX = AUTH_PREFIX + "/oidc";
    private static final String OIDC_COOKIE = "attn_oidc";
    private static final int OIDC_COOKIE_SECONDS = 600;
    private static final String SSO_BUSY = "too many sign-ins wait for the identity provider; "
            + "start the sign-in again in a moment";
    private static final String SSO_BUSY_RETRY_SECONDS = "5";
    private static final String RESET_OFF = "password reset is not configured";
    private static final String VERIFICATION_OFF = "email verification is off";
    private static final String LINK_RETRY_SECONDS = "3600";
    private static final String SSO_OFF = "single sign-on is not configured";

    private final ApiSupport api;
    private final Accounts.Service accounts;
    private volatile Oidc oidc;
    private volatile Oidc.Policy policy;

    void withSingleSignOn(Oidc oidc, Oidc.Policy policy) {
        this.policy = policy;
        this.oidc = oidc;
    }

    AuthApi(ApiSupport api, Accounts.Service accounts) {
        this.api = api;
        this.accounts = accounts;
    }

    /** Routes everything under /api/auth and /api/users. */
    void handle(HttpExchange x) throws IOException {
        String path = x.getRequestURI().getPath();
        if (path.equals(AUTH_PREFIX + "/status")) {
            status(x);
        } else if (path.equals(AUTH_PREFIX + "/login")) {
            login(x);
        } else if (path.equals(AUTH_PREFIX + "/signup")) {
            signUp(x);
        } else if (path.equals(AUTH_PREFIX + "/password-reset")) {
            linkRequest(x, accounts.passwordResetEnabled(), RESET_OFF, accounts::requestReset);
        } else if (path.equals(AUTH_PREFIX + "/verify-email/resend")) {
            linkRequest(x, accounts.verificationRequired(), VERIFICATION_OFF, accounts::requestVerification);
        } else if (path.equals(AUTH_PREFIX + "/password-reset/confirm")) {
            resetConfirm(x);
        } else if (path.equals(AUTH_PREFIX + "/verify-email")) {
            verifyEmail(x);
        } else if (path.equals(AUTH_PREFIX + "/logout")) {
            logout(x);
        } else if (path.equals(AUTH_PREFIX + "/me")) {
            me(x);
        } else if (path.equals(OIDC_PREFIX + "/start")) {
            oidcStart(x);
        } else if (path.equals(OIDC_PREFIX + "/callback")) {
            oidcCallback(x);
        } else if (path.equals(USERS_PREFIX) || path.startsWith(USERS_PREFIX + "/")) {
            users(x, path.substring(USERS_PREFIX.length()).replaceAll("^/+|/+$", ""));
        } else {
            api.error(x, 404, "not found");
        }
    }

    private void status(HttpExchange x) throws IOException {
        if (!"GET".equals(x.getRequestMethod())) {
            api.methodNotAllowed(x, "GET");
            return;
        }
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("sessions", true);
        body.put("needsSetup", !accounts.hasUsers());
        Map<String, Object> sso = new LinkedHashMap<>();
        sso.put("enabled", oidc != null);
        if (oidc != null) {
            sso.put("name", oidc.name());
            sso.put("startPath", OIDC_PREFIX + "/start");
        }
        body.put("sso", sso);
        body.put("signup", accounts.signupEnabled());
        body.put("passwordReset", accounts.passwordResetEnabled());
        body.put("emailVerification", accounts.verificationRequired() ? "required" : "off");
        api.reply(x, 200, body);
    }

    private void login(HttpExchange x) throws IOException {
        if (!"POST".equals(x.getRequestMethod())) {
            api.methodNotAllowed(x, "POST");
            return;
        }
        Optional<JsonNode> in = api.readJson(x);
        if (in.isEmpty()) {
            return;
        }
        try {
            Accounts.Login login = accounts.login(text(in.get(), "email"), text(in.get(), "password"), api.clientAddress(x));
            setCookie(x, login.token(), login.session().expiresAt());
            Map<String, Object> body = new LinkedHashMap<>();
            body.put("user", view(login.user()));
            body.put("csrfToken", login.session().csrf());
            body.put("expiresAt", DateTimeFormatter.ISO_INSTANT.format(login.session().expiresAt()));
            api.reply(x, 200, body);
        } catch (AccountException e) {
            switch (e.kind()) {
                case LOCKED -> {
                    x.getResponseHeaders().set("Retry-After", Long.toString(LOGIN_RETRY_SECONDS));
                    api.error(x, 429, e.getMessage());
                }
                case INVALID_CREDENTIALS -> api.error(x, 401, e.getMessage());
                case EMAIL_NOT_VERIFIED -> api.reply(x, 403, Map.of("error", e.getMessage(), "code", "unverified"));
                case PENDING_APPROVAL -> api.reply(x, 403, Map.of("error", e.getMessage(), "code", "pending"));
                case ACCOUNT_REJECTED -> api.reply(x, 403, Map.of("error", e.getMessage(), "code", "rejected"));
                default -> failed(x, "login", e);
            }
        }
    }

    private void signUp(HttpExchange x) throws IOException {
        if (!"POST".equals(x.getRequestMethod())) {
            api.methodNotAllowed(x, "POST");
            return;
        }
        Optional<JsonNode> in = api.readJson(x);
        if (in.isEmpty()) {
            return;
        }
        try {
            accounts.signUp(text(in.get(), "email"), text(in.get(), "name"), text(in.get(), "password"), api.clientAddress(x));
            String message = accounts.verificationRequired()
                    ? "your request was received; check your email to verify your address, then an admin must approve it before you can sign in"
                    : "your request was received; an admin must approve it before you can sign in";
            api.reply(x, 202, Map.of("status", "pending", "message", message));
        } catch (AccountException e) {
            switch (e.kind()) {
                case SIGNUP_DISABLED -> api.error(x, 404, e.getMessage());
                case TOO_MANY_SIGNUPS -> {
                    x.getResponseHeaders().set("Retry-After", Long.toString(SIGNUP_RETRY_SECONDS));
                    api.error(x, 429, e.getMessage());
                }
                case INVALID_INPUT, WEAK_PASSWORD -> api.error(x, 400, e.getMessage());
                default -> failed(x, "sign-up", e);
            }
        }
    }

    private void logout(HttpExchange x) throws IOException {
        if (!"POST".equals(x.getRequestMethod())) {
            api.methodNotAllowed(x, "POST");
            return;
        }
        if (api.authenticate(x) == null) {
            return;
        }
        accounts.logout(api.sessionToken(x));
        clearCookie(x);
        api.replyEmpty(x, 204);
    }

    private void me(HttpExchange x) throws IOException {
        if (!"GET".equals(x.getRequestMethod())) {
            api.methodNotAllowed(x, "GET");
            return;
        }
        ApiSupport.Principal p = api.authenticate(x);
        if (p == null) {
            return;
        }
        Map<String, Object> body = new LinkedHashMap<>();
        if (p.service()) {
            body.put("via", "apikey");
            body.put("user", Map.of("id", "", "email", "api-key", "name", "Service", "role", Accounts.ROLE_ADMIN,
                    "disabled", false, "status", Accounts.STATUS_ACTIVE, "emailVerified", true));
        } else {
            body.put("via", "session");
            body.put("user", view(p.user()));
            body.put("csrfToken", p.session().csrf());
        }
        api.reply(x, 200, body);
    }

    private void users(HttpExchange x, String id) throws IOException {
        ApiSupport.Principal p = api.authenticate(x);
        if (p == null) {
            return;
        }
        if (!p.admin()) {
            api.error(x, 403, "admin access required");
            return;
        }
        String method = x.getRequestMethod();
        try {
            if (id.isEmpty() && "GET".equals(method)) {
                List<Map<String, Object>> views = new ArrayList<>();
                for (User u : accounts.users()) {
                    views.add(view(u));
                }
                api.reply(x, 200, Map.of("users", views));
            } else if (id.isEmpty() && "POST".equals(method)) {
                Optional<JsonNode> in = api.readJson(x);
                if (in.isEmpty()) {
                    return;
                }
                String role = text(in.get(), "role");
                User created = accounts.createUser(p.actor(), text(in.get(), "email"), text(in.get(), "name"),
                        role.isEmpty() ? Accounts.ROLE_MEMBER : role, text(in.get(), "password"));
                api.reply(x, 201, view(created));
            } else if (!id.isEmpty() && !id.contains("/") && "PATCH".equals(method)) {
                Optional<JsonNode> in = api.readJson(x);
                if (in.isEmpty()) {
                    return;
                }
                JsonNode n = in.get();
                Accounts.Patch patch = new Accounts.Patch(optional(n, "name"), optional(n, "role"),
                        n.hasNonNull("disabled") ? n.get("disabled").asBoolean() : null, optional(n, "password"), optional(n, "status"));
                api.reply(x, 200, view(accounts.updateUser(p.actor(), id, patch)));
            } else {
                api.error(x, 405, "method not allowed");
            }
        } catch (AccountException e) {
            switch (e.kind()) {
                case INVALID_INPUT, WEAK_PASSWORD -> api.error(x, 400, e.getMessage());
                case EMAIL_TAKEN, LAST_ADMIN -> api.error(x, 409, e.getMessage());
                case NOT_FOUND -> api.error(x, 404, "user not found");
                default -> failed(x, "account request", e);
            }
        }
    }

    // ---- password reset and email verification -----------------------------------------------------------

    /** Asks for an email link. The answer is the same for each email. */
    private interface LinkAsk {
        void ask(String email, String ip);
    }

    private void linkRequest(HttpExchange x, boolean on, String offMessage, LinkAsk ask) throws IOException {
        if (!linkPost(x, on, offMessage)) {
            return;
        }
        Optional<JsonNode> in = api.readJson(x);
        if (in.isEmpty()) {
            return;
        }
        String email = text(in.get(), "email");
        if (email.trim().isEmpty()) {
            api.error(x, 400, "email is required");
            return;
        }
        try {
            ask.ask(email, api.clientAddress(x));
            api.reply(x, 202, Map.of("status", "requested"));
        } catch (RuntimeException e) {
            linkFailure(x, e);
        }
    }

    /** POST /api/auth/password-reset/confirm {"token","password"} */
    private void resetConfirm(HttpExchange x) throws IOException {
        if (!linkPost(x, accounts.passwordResetEnabled(), RESET_OFF)) {
            return;
        }
        Optional<JsonNode> in = api.readJson(x);
        if (in.isEmpty()) {
            return;
        }
        try {
            accounts.confirmReset(text(in.get(), "token"), text(in.get(), "password"), api.clientAddress(x));
            api.replyEmpty(x, 204);
        } catch (RuntimeException e) {
            linkFailure(x, e);
        }
    }

    /** POST /api/auth/verify-email {"token"} */
    private void verifyEmail(HttpExchange x) throws IOException {
        if (!linkPost(x, accounts.verificationRequired(), VERIFICATION_OFF)) {
            return;
        }
        Optional<JsonNode> in = api.readJson(x);
        if (in.isEmpty()) {
            return;
        }
        try {
            accounts.verify(text(in.get(), "token"), api.clientAddress(x));
            api.replyEmpty(x, 204);
        } catch (RuntimeException e) {
            linkFailure(x, e);
        }
    }

    /** Refuses a wrong method and a feature that is off. It does this before it reads the body. */
    private boolean linkPost(HttpExchange x, boolean on, String offMessage) throws IOException {
        if (!"POST".equals(x.getRequestMethod())) {
            api.methodNotAllowed(x, "POST");
            return false;
        }
        if (!on) {
            api.error(x, 503, offMessage);
            return false;
        }
        return true;
    }

    /**
     * Answers a failed link request. Any other failure answers 500 and logs the class of the error only. The message
     * of a database error can quote the hash of a token, so it is never logged.
     */
    private void linkFailure(HttpExchange x, RuntimeException failure) throws IOException {
        if (failure instanceof AccountException e) {
            switch (e.kind()) {
                case TOO_MANY_REQUESTS -> {
                    x.getResponseHeaders().set("Retry-After", LINK_RETRY_SECONDS);
                    api.error(x, 429, e.getMessage());
                    return;
                }
                case INVALID_LINK, WEAK_PASSWORD -> {
                    api.error(x, 400, e.getMessage());
                    return;
                }
                default -> { }
            }
        }
        LOG.error("account link request failed error={}", failure.getClass().getSimpleName());
        api.error(x, 500, "internal error");
    }

    // ---- single sign-on -----------------------------------------------------------------------------------

    /** Sends the browser to the identity provider. Public; as in Go, the method is not examined. */
    private void oidcStart(HttpExchange x) throws IOException {
        if (oidc == null) {
            api.error(x, 404, SSO_OFF);
            return;
        }
        Oidc.Start start;
        try {
            start = oidc.begin();
        } catch (Oidc.BusyException e) {
            signInBusy(x, e);
            return;
        } catch (Oidc.OidcException e) {
            LOG.error("sso start failed error={}", e.getMessage());
            redirectToConsole(x, "failed");
            return;
        }
        // SameSite=Lax: the provider's redirect back is a cross-site navigation.
        x.getResponseHeaders().add("Set-Cookie", OIDC_COOKIE + "=" + Oidc.seal(policy.secret(), start.transaction())
                + "; Path=" + OIDC_PREFIX + "; Max-Age=" + OIDC_COOKIE_SECONDS + "; HttpOnly" + secureFlag(x)
                + "; SameSite=Lax");
        redirect(x, start.url());
    }

    /** Finishes single sign-on and starts a session. The browser gets an outcome word, never a reason. */
    private void oidcCallback(HttpExchange x) throws IOException {
        if (oidc == null) {
            api.error(x, 404, SSO_OFF);
            return;
        }
        x.getResponseHeaders().add("Set-Cookie", OIDC_COOKIE + "=; Path=" + OIDC_PREFIX + "; Max-Age=0; HttpOnly"
                + secureFlag(x) + "; SameSite=" + api.sameSite());
        Map<String, String> query;
        try {
            query = Query.parse(x.getRequestURI().getRawQuery());
        } catch (IllegalArgumentException e) {
            redirectToConsole(x, "failed");
            return;
        }
        if (!query.getOrDefault("error", "").isEmpty()) {
            redirectToConsole(x, "denied");
            return;
        }
        Oidc.Claims claims;
        try {
            Oidc.Transaction tx = Oidc.open(policy.secret(), api.cookie(x, OIDC_COOKIE));
            claims = oidc.complete(tx, query.getOrDefault("state", ""), query.getOrDefault("code", ""));
        } catch (Oidc.BusyException e) {
            signInBusy(x, e);
            return;
        } catch (Oidc.OidcException e) {
            LOG.warn("sso sign-in rejected error={}", e.getMessage());
            redirectToConsole(x, "failed");
            return;
        }
        Accounts.Login login;
        try {
            login = accounts.loginFederated(claims.issuer(), claims.subject(), claims.email(), claims.emailVerified(),
                    claims.name(), policy.allowedDomains(), api.clientAddress(x));
        } catch (RuntimeException e) {
            if (!(e instanceof AccountException a && a.kind() == AccountException.Kind.NOT_ALLOWED)) {
                LOG.error("sso login failed error={}", e.getMessage());
            }
            redirectToConsole(x, "denied");
            return;
        }
        setCookie(x, login.token(), login.session().expiresAt());
        redirectToConsole(x, "");
    }

    /** Refuses a sign-in at once, because too many already wait for the provider. */
    private void signInBusy(HttpExchange x, Oidc.BusyException e) throws IOException {
        LOG.warn("sso sign-in refused error={}", e.getMessage());
        x.getResponseHeaders().set("Retry-After", SSO_BUSY_RETRY_SECONDS);
        api.error(x, 503, SSO_BUSY);
    }

    private void redirectToConsole(HttpExchange x, String outcome) throws IOException {
        redirect(x, consoleAddress(policy.consoleUrl(), outcome));
    }

    /** The console's address, with {@code signin=<outcome>} in its query when there is an outcome. */
    static String consoleAddress(String consoleUrl, String outcome) {
        String dest = consoleUrl.isEmpty() ? "/" : consoleUrl;
        if (outcome.isEmpty()) {
            return dest;
        }
        int hash = dest.indexOf('#');
        String fragment = hash < 0 ? "" : dest.substring(hash);
        String address = hash < 0 ? dest : dest.substring(0, hash);
        int mark = address.indexOf('?');
        Map<String, String> query = new TreeMap<>();
        try {
            query.putAll(Query.parse(mark < 0 ? "" : address.substring(mark + 1)));
        } catch (IllegalArgumentException e) {
            // an unreadable query in the operator's own setting is replaced
        }
        query.put("signin", outcome);
        return (mark < 0 ? address : address.substring(0, mark)) + "?" + Oidc.encodeForm(query) + fragment;
    }

    private void redirect(HttpExchange x, String location) throws IOException {
        x.getResponseHeaders().set("Location", location);
        api.replyEmpty(x, 302);
    }

    // ---- helpers ------------------------------------------------------------------------------------------

    private void failed(HttpExchange x, String what, RuntimeException e) throws IOException {
        LOG.error("{} failed error={}", what, e.getMessage());
        api.error(x, 500, "internal error");
    }

    private static Map<String, Object> view(User u) {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("id", u.id());
        m.put("email", u.email());
        m.put("name", u.name());
        m.put("role", u.role());
        m.put("disabled", u.disabled());
        m.put("status", u.statusOrActive());
        m.put("emailVerified", u.emailVerified());
        return m;
    }

    private static String text(JsonNode n, String field) {
        JsonNode v = n.get(field);
        return v == null || v.isNull() ? "" : v.asText("");
    }

    private static String optional(JsonNode n, String field) {
        return n.hasNonNull(field) ? n.get(field).asText() : null;
    }

    private void setCookie(HttpExchange x, String token, Instant expires) {
        long maxAge = Math.max(0, Duration.between(Instant.now(), expires).toSeconds());
        String expiresText = DateTimeFormatter.RFC_1123_DATE_TIME.format(expires.atZone(ZoneOffset.UTC));
        x.getResponseHeaders().add("Set-Cookie", SESSION_COOKIE + "=" + token + "; Path=/; Expires=" + expiresText
                + "; Max-Age=" + maxAge + "; HttpOnly" + secureFlag(x) + "; SameSite=" + api.sameSite());
    }

    private void clearCookie(HttpExchange x) {
        x.getResponseHeaders().add("Set-Cookie", SESSION_COOKIE + "=; Path=/; Max-Age=0; HttpOnly" + secureFlag(x)
                + "; SameSite=" + api.sameSite());
    }

    private String secureFlag(HttpExchange x) {
        return api.secureCookie(x) ? "; Secure" : "";
    }
}
