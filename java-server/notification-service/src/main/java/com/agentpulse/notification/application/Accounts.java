package com.agentpulse.notification.application;

import com.agentpulse.notification.domain.StoredText;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.security.SecureRandom;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayDeque;
import java.util.Base64;
import java.util.Deque;
import java.util.HexFormat;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;
import java.util.regex.Pattern;

/**
 * People who can sign in: accounts, sessions and self sign-up with admin approval. Behaviour, messages and
 * the stored shape match the Go service ({@code pkg/auth}), which owns the schema.
 */
public final class Accounts {
    public static final String ROLE_ADMIN = "admin";
    public static final String ROLE_MEMBER = "member";
    public static final String STATUS_ACTIVE = "active";
    public static final String STATUS_PENDING = "pending";
    public static final String STATUS_REJECTED = "rejected";

    private Accounts() {}

    /**
     * A person who can sign in. {@code status} empty means active, so older accounts keep working.
     * {@code emailVerified} is false only for an account that did not prove its address; {@link Store#updateUser}
     * does not change it.
     */
    public record User(String id, String email, String name, String role, String passwordHash, boolean disabled,
                       String status, Instant createdAt, boolean emailVerified) {
        /** An account whose address counts as verified, as the column default does. */
        public User(String id, String email, String name, String role, String passwordHash, boolean disabled,
                    String status, Instant createdAt) {
            this(id, email, name, role, passwordHash, disabled, status, createdAt, true);
        }

        /** Whether the account may sign in: not disabled, and approved. */
        public boolean active() {
            return !disabled && (status == null || status.isEmpty() || STATUS_ACTIVE.equals(status));
        }

        public String statusOrActive() {
            return status == null || status.isEmpty() ? STATUS_ACTIVE : status;
        }
    }

    /** A signed-in browser. {@code hash} is the SHA-256 of the cookie token, so a database leak hands out no live session. */
    public record Session(String hash, String userId, String csrf, Instant expiresAt, Instant createdAt) {}

    /** One security-relevant action. Details never hold secrets. */
    public record AuditEntry(Instant at, String actor, String action, String target, String ip, String detail) {}

    /** The result of a successful sign-in; {@code token} is shown once and never stored. */
    public record Login(String token, Session session, User user) {}

    /** A signed-in person's identity, as found from a cookie. */
    public record Authenticated(User user, Session session) {}

    /** A partial account update; null fields are left alone. */
    public record Patch(String name, String role, Boolean disabled, String password, String status) {
        public static Patch none() {
            return new Patch(null, null, null, null, null);
        }

        public Patch withStatus(String value) {
            return new Patch(name, role, disabled, password, value);
        }

        public Patch withRole(String value) {
            return new Patch(name, value, disabled, password, status);
        }

        public Patch withDisabled(Boolean value) {
            return new Patch(name, role, value, password, status);
        }

        public Patch withName(String value) {
            return new Patch(value, role, disabled, password, status);
        }

        public Patch withPassword(String value) {
            return new Patch(name, role, disabled, value, status);
        }
    }

    /** Where users, sessions and the audit trail live. Implementations: in memory, and PostgreSQL. */
    public interface Store {
        /** Adds a user; throws {@link AccountException} of kind EMAIL_TAKEN when the email exists. */
        void createUser(User user);

        Optional<User> userById(String id);

        Optional<User> userByEmail(String email);

        /** The account that an identity provider's {@code (issuer, subject)} is linked to. */
        Optional<User> userByIdentity(String issuer, String subject);

        /** Links an identity to an account; a second link of the same identity replaces the first. */
        void linkIdentity(String userId, String issuer, String subject);

        List<User> listUsers();

        /** Marks the address of an account as verified. */
        void setEmailVerified(String userId);

        /** Sets the password hash of an account to empty and changes nothing else; throws NOT_FOUND for an unknown id. */
        void clearPassword(String userId);

        /** Replaces name, role, password hash, disabled and status; throws NOT_FOUND for an unknown id. */
        void updateUser(User user);

        int countUsers();

        /** Counts enabled, approved admins, so the last one can never be removed. */
        int countActiveAdmins();

        void createSession(Session session);

        Optional<Session> sessionByHash(String hash);

        void deleteSession(String hash);

        void deleteUserSessions(String userId);

        void deleteExpiredSessions(Instant now);

        void addAudit(AuditEntry entry);

        /** Newest first. */
        List<AuditEntry> listAudit(int limit);
    }

    /** A refusal the HTTP layer maps to a status code. Messages match the Go service word for word. */
    public static final class AccountException extends RuntimeException {
        public enum Kind {
            INVALID_CREDENTIALS, LOCKED, PENDING_APPROVAL, ACCOUNT_REJECTED, SIGNUP_DISABLED, TOO_MANY_SIGNUPS,
            INVALID_INPUT, WEAK_PASSWORD, EMAIL_TAKEN, LAST_ADMIN, NOT_FOUND, UNAUTHENTICATED, NOT_ALLOWED
        }

        private final Kind kind;

        public AccountException(Kind kind, String message) {
            super(message);
            this.kind = kind;
        }

        public Kind kind() {
            return kind;
        }
    }

    static AccountException invalid(String message) {
        return new AccountException(AccountException.Kind.INVALID_INPUT, "invalid input: " + message);
    }

    static AccountException weakPassword() {
        return new AccountException(AccountException.Kind.WEAK_PASSWORD,
                "password must be between " + PasswordHasher.MIN_LENGTH + " and " + PasswordHasher.MAX_LENGTH + " characters");
    }

    /** Counts failures and locks a key after too many inside a window. Per-address limits are looser than per-account ones. */
    static final class Limiter {
        private static final int IP_FACTOR = 5;
        private final int max;
        private final Duration window;
        private final Clock clock;
        private final Map<String, Deque<Instant>> failures = new HashMap<>();
        private static final int MAX_TRACKED = 10_000;

        Limiter(int max, Duration window, Clock clock) {
            this.max = max;
            this.window = window;
            this.clock = clock;
        }

        synchronized boolean locked(String... keys) {
            for (String key : keys) {
                if (recent(key) >= maxFor(key)) {
                    return true;
                }
            }
            return false;
        }

        synchronized void fail(String... keys) {
            Instant now = clock.instant();
            for (String key : keys) {
                if (failures.size() >= MAX_TRACKED && !failures.containsKey(key)) {
                    prune(now);
                    if (failures.size() >= MAX_TRACKED) {
                        continue; // bounded memory: a spray of keys cannot grow it without limit
                    }
                }
                failures.computeIfAbsent(key, k -> new ArrayDeque<>()).addLast(now);
            }
        }

        synchronized void reset(String key) {
            failures.remove(key);
        }

        private int maxFor(String key) {
            return key.startsWith("ip:") ? max * IP_FACTOR : max;
        }

        private int recent(String key) {
            Deque<Instant> q = failures.get(key);
            if (q == null) {
                return 0;
            }
            Instant cutoff = clock.instant().minus(window);
            while (!q.isEmpty() && q.peekFirst().isBefore(cutoff)) {
                q.removeFirst();
            }
            if (q.isEmpty()) {
                failures.remove(key);
                return 0;
            }
            return q.size();
        }

        private void prune(Instant now) {
            Instant cutoff = now.minus(window);
            failures.values().removeIf(q -> q.peekLast() == null || q.peekLast().isBefore(cutoff));
        }
    }

    /** The use cases: sign-in, sign-up, sessions and account management. */
    public static final class Service {
        private static final int MAX_FAILURES = 5;
        private static final Duration LOCKOUT = Duration.ofMinutes(15);
        private static final int SIGNUP_MAX = 20;
        private static final Duration SIGNUP_WINDOW = Duration.ofHours(1);
        private static final Pattern EMAIL = Pattern.compile("^[^@\\s<>\",;:()\\[\\]\\\\]+@[^@\\s<>\",;:()\\[\\]\\\\]+\\.[^@\\s<>\",;:()\\[\\]\\\\]+$");
        private static final SecureRandom RANDOM = new SecureRandom();

        /** Verified against when an account does not exist, so an unknown email takes as long as a real one. */
        private static final class DummyHash {
            static final String VALUE = PasswordHasher.hash("not-a-real-password");
        }

        private final Store store;
        private final Duration ttl;
        private final Clock clock;
        private final Limiter limiter;
        private final Limiter signupLimiter;
        private volatile boolean signup;

        public Service(Store store, Duration ttl, Clock clock) {
            this.store = store;
            this.ttl = ttl.isZero() || ttl.isNegative() ? Duration.ofHours(12) : ttl;
            this.clock = clock;
            this.limiter = new Limiter(MAX_FAILURES, LOCKOUT, clock);
            this.signupLimiter = new Limiter(SIGNUP_MAX, SIGNUP_WINDOW, clock);
        }

        /** Switches self sign-up on or off. When on, a new account is pending until an admin approves it. */
        public Service withSignup(boolean enabled) {
            this.signup = enabled;
            return this;
        }

        public boolean signupEnabled() {
            return signup;
        }

        public Duration sessionTtl() {
            return ttl;
        }

        public boolean hasUsers() {
            return store.countUsers() > 0;
        }

        /** Creates the first admin when there are no users; does nothing otherwise, so a restart cannot reset a password. */
        public boolean bootstrap(String email, String password) {
            if (store.countUsers() > 0) {
                return false;
            }
            create("system", email, "", ROLE_ADMIN, password);
            return true;
        }

        public Login login(String email, String password, String ip) {
            String normalized = normalize(email);
            if (limiter.locked("email:" + normalized, "ip:" + ip)) {
                audit(normalized, "login.locked", "", ip, "");
                throw new AccountException(AccountException.Kind.LOCKED, "too many failed sign-ins; try again later");
            }
            Optional<User> found = store.userByEmail(normalized);
            String hash = found.map(User::passwordHash).filter(h -> !h.isEmpty()).orElse(DummyHash.VALUE);
            boolean verified = PasswordHasher.verify(hash, password == null ? "" : password);
            if (!verified || found.isEmpty() || found.get().passwordHash().isEmpty() || found.get().disabled()) {
                limiter.fail("email:" + normalized, "ip:" + ip);
                audit(normalized, "login.failed", "", ip, "");
                throw new AccountException(AccountException.Kind.INVALID_CREDENTIALS, "incorrect email or password");
            }
            User user = found.get();
            limiter.reset("email:" + normalized);
            if (STATUS_PENDING.equals(user.status())) {
                audit(user.email(), "login.denied", "", ip, "pending approval");
                throw new AccountException(AccountException.Kind.PENDING_APPROVAL, "your account is waiting for approval");
            }
            if (STATUS_REJECTED.equals(user.status())) {
                audit(user.email(), "login.denied", "", ip, "sign-up rejected");
                throw new AccountException(AccountException.Kind.ACCOUNT_REJECTED, "your sign-up was not approved");
            }
            Login login = startSession(user);
            audit(user.email(), "login", "", ip, "password");
            return login;
        }

        /**
         * Starts a session for a person that an identity provider verified, as Go's {@code LoginFederated} does. The
         * account is found by {@code (issuer, subject)}. Without such a link, {@code emailVerified} must be true. The
         * account is then found by email (and linked), or created as a member when the email's domain is in
         * {@code allowedDomains}. An empty list creates nothing.
         */
        public Login loginFederated(String issuer, String subject, String email, boolean emailVerified, String name,
                                    List<String> allowedDomains, String ip) {
            String normalized = normalize(email);
            if (issuer == null || issuer.isEmpty() || subject == null || subject.isEmpty()) {
                throw notAllowed();
            }
            Optional<User> linked = store.userByIdentity(issuer, subject);
            User user = linked.isPresent() ? linked.get()
                    : linkByEmail(issuer, subject, normalized, emailVerified, name, allowedDomains, ip);
            if (!user.active()) {
                audit(user.email(), "login.denied", "", ip, "disabled or not approved");
                throw notAllowed();
            }
            Login login = startSession(user);
            audit(user.email(), "login", "", ip, "sso");
            return login;
        }

        private User linkByEmail(String issuer, String subject, String email, boolean emailVerified, String name,
                                 List<String> allowedDomains, String ip) {
            if (!usableClaimEmail(email)) {
                audit(email, "login.denied", "", ip, "no usable email from identity provider");
                throw notAllowed();
            }
            // An unverified email must not give access to the account that has it, nor make a new one.
            if (!emailVerified) {
                audit(email, "login.denied", "", ip, "email not verified by identity provider");
                throw notAllowed();
            }
            Optional<User> existing = store.userByEmail(email);
            User user;
            if (existing.isPresent()) {
                user = existing.get();
            } else {
                if (!domainAllowed(email, allowedDomains)) {
                    audit(email, "login.denied", "", ip, "domain not allowed");
                    throw notAllowed();
                }
                user = new User(newId(), email, cleanName(name), ROLE_MEMBER, "", false, STATUS_ACTIVE, clock.instant());
                store.createUser(user);
                audit(email, "user.provisioned", user.id(), ip, "from identity provider");
            }
            // A disabled, pending or rejected account is refused before any change: no link, no password removal.
            if (!user.active()) {
                audit(user.email(), "login.denied", "", ip, "disabled or not approved");
                throw notAllowed();
            }
            // A password on the account can belong to a different person who used this address.
            // The order is fixed: remove the password, end the sessions, then link. The sessions always end, also
            // without a password: a stopped earlier link can have removed the password and not ended the sessions.
            boolean hadPassword = !user.passwordHash().isEmpty();
            String id = user.id();
            if (hadPassword) {
                step(user, ip, "password removal failed", () -> store.clearPassword(id));
                user = new User(user.id(), user.email(), user.name(), user.role(), "", user.disabled(), user.status(),
                        user.createdAt(), user.emailVerified());
            }
            step(user, ip, "session end failed", () -> store.deleteUserSessions(id));
            step(user, ip, "link failed", () -> store.linkIdentity(id, issuer, subject));
            audit(user.email(), "sso.linked", user.id(), ip, hadPassword
                    ? "identity provider linked; password removed and sessions ended" : "identity provider linked; sessions ended");
            // The provider verified the address. The account has no password after a link, so it is verified.
            if (!user.emailVerified()) {
                store.setEmailVerified(user.id());
                user = new User(user.id(), user.email(), user.name(), user.role(), user.passwordHash(),
                        user.disabled(), user.status(), user.createdAt(), true);
            }
            return user;
        }

        /** Runs one step of a link. A failure writes the audit line sso.link_failed and is thrown again. */
        private void step(User user, String ip, String detail, Runnable action) {
            try {
                action.run();
            } catch (RuntimeException e) {
                audit(user.email(), "sso.link_failed", user.id(), ip, detail);
                throw e;
            }
        }

        private static AccountException notAllowed() {
            return new AccountException(AccountException.Kind.NOT_ALLOWED, "this account is not allowed to sign in");
        }

        /** One "@" with text on both sides and no spaces or address punctuation. A dot is not necessary, as in Go. */
        private static boolean usableClaimEmail(String email) {
            int at = email.indexOf('@');
            return at > 0 && at == email.lastIndexOf('@') && at < email.length() - 1
                    && email.chars().noneMatch(c -> c <= ' ' || "<>\",;:()[]\\".indexOf(c) >= 0);
        }

        private static boolean domainAllowed(String email, List<String> allowed) {
            String domain = email.substring(email.lastIndexOf('@') + 1);
            return allowed.stream().anyMatch(d -> d.trim().equalsIgnoreCase(domain));
        }

        /**
         * Records a request for an account. It starts as a pending member whose password is already hashed, and
         * nothing can be done with it until an admin approves it. A repeat request for an existing email succeeds
         * silently and changes nothing, so the caller learns nothing about who has an account.
         */
        public void signUp(String email, String name, String password, String ip) {
            if (!signup) {
                throw new AccountException(AccountException.Kind.SIGNUP_DISABLED, "sign-up is not available");
            }
            String key = "signup:" + ip;
            if (signupLimiter.locked(key)) {
                audit(normalize(email), "signup.throttled", "", ip, "");
                throw new AccountException(AccountException.Kind.TOO_MANY_SIGNUPS, "too many sign-up requests; try again later");
            }
            signupLimiter.fail(key); // every attempt counts, successful or not
            String normalized = normalize(email);
            requireEmail(normalized);
            if (!PasswordHasher.acceptable(password)) {
                throw weakPassword();
            }
            User user = new User(newId(), normalized, cleanName(name), ROLE_MEMBER,
                    PasswordHasher.hash(password), false, STATUS_PENDING, clock.instant());
            try {
                store.createUser(user);
            } catch (AccountException e) {
                if (e.kind() == AccountException.Kind.EMAIL_TAKEN) {
                    audit(normalized, "signup.duplicate", "", ip, "");
                    return;
                }
                throw e;
            }
            audit(normalized, "signup.requested", user.id(), ip, "pending approval");
        }

        /** Finds who a cookie belongs to. Disabled, pending and rejected accounts never authenticate. */
        public Optional<Authenticated> authenticate(String token) {
            if (token == null || token.isEmpty()) {
                return Optional.empty();
            }
            Optional<Session> session = store.sessionByHash(hashToken(token));
            if (session.isEmpty() || !session.get().expiresAt().isAfter(clock.instant())) {
                return Optional.empty();
            }
            Optional<User> user = store.userById(session.get().userId());
            if (user.isEmpty() || !user.get().active()) {
                return Optional.empty();
            }
            return Optional.of(new Authenticated(user.get(), session.get()));
        }

        public void logout(String token) {
            if (token != null && !token.isEmpty()) {
                store.deleteSession(hashToken(token));
            }
        }

        /** Adds an account; {@code actor} is the email of the admin doing it. */
        public User createUser(String actor, String email, String name, String role, String password) {
            return create(actor, email, name, role, password);
        }

        /** Changes an account. Demoting or disabling the last active admin is refused. */
        public User updateUser(String actor, String id, Patch patch) {
            User user = store.userById(id).orElseThrow(() -> new AccountException(AccountException.Kind.NOT_FOUND, "not found"));
            boolean wasActiveAdmin = ROLE_ADMIN.equals(user.role()) && user.active();
            boolean endSessions = false;
            String name = user.name();
            String role = user.role();
            boolean disabled = user.disabled();
            String hash = user.passwordHash();
            String status = user.status();
            if (patch.name() != null) {
                name = cleanName(patch.name());
            }
            if (patch.role() != null) {
                if (!ROLE_ADMIN.equals(patch.role()) && !ROLE_MEMBER.equals(patch.role())) {
                    throw invalid("role must be admin or member");
                }
                role = patch.role();
            }
            if (patch.disabled() != null) {
                endSessions = endSessions || (patch.disabled() && !disabled);
                disabled = patch.disabled();
            }
            if (patch.status() != null) {
                if (!STATUS_ACTIVE.equals(patch.status()) && !STATUS_REJECTED.equals(patch.status())) {
                    throw invalid("status must be active or rejected");
                }
                boolean unchanged = patch.status().equals(status) || ((status == null || status.isEmpty()) && STATUS_ACTIVE.equals(patch.status()));
                endSessions = endSessions || !unchanged;
                status = patch.status();
            }
            if (patch.password() != null) {
                if (!PasswordHasher.acceptable(patch.password())) {
                    throw weakPassword();
                }
                hash = PasswordHasher.hash(patch.password());
                endSessions = true;
            }
            User updated = new User(user.id(), user.email(), name, role, hash, disabled, status, user.createdAt(),
                    user.emailVerified());
            if (wasActiveAdmin && (!ROLE_ADMIN.equals(role) || !updated.active()) && store.countActiveAdmins() <= 1) {
                throw new AccountException(AccountException.Kind.LAST_ADMIN, "there must be at least one enabled admin");
            }
            store.updateUser(updated);
            if (endSessions) {
                store.deleteUserSessions(updated.id());
            }
            audit(actor, "user.updated", updated.id(), "", describe(patch));
            return updated;
        }

        public List<User> users() {
            return store.listUsers();
        }

        public List<AuditEntry> audit(int limit) {
            return store.listAudit(limit);
        }

        // ---- internals ----------------------------------------------------------------------------------------

        private User create(String actor, String email, String name, String role, String password) {
            String normalized = normalize(email);
            requireEmail(normalized);
            if (!ROLE_ADMIN.equals(role) && !ROLE_MEMBER.equals(role)) {
                throw invalid("role must be admin or member");
            }
            String hash = "";
            if (password != null && !password.isEmpty()) {
                if (!PasswordHasher.acceptable(password)) {
                    throw weakPassword();
                }
                hash = PasswordHasher.hash(password);
            }
            User user = new User(newId(), normalized, cleanName(name), role, hash, false, STATUS_ACTIVE, clock.instant());
            store.createUser(user);
            audit(actor, "user.created", user.id(), "", "role " + role);
            return user;
        }

        private void requireEmail(String email) {
            if (email.length() > 254 || !EMAIL.matcher(email).matches()) {
                throw invalid("a valid email is required");
            }
        }

        private Login startSession(User user) {
            String token = randomToken();
            Session session = new Session(hashToken(token), user.id(), randomToken(), clock.instant().plus(ttl), clock.instant());
            store.createSession(session);
            store.deleteExpiredSessions(clock.instant());
            return new Login(token, session, user);
        }

        /** Records an entry for an action taken elsewhere (for example an override), so the security log has one place. */
        public void auditEvent(String actor, String action, String target, String ip, String detail) {
            audit(actor, action, target, ip, detail);
        }

        private void audit(String actor, String action, String target, String ip, String detail) {
            try {
                store.addAudit(new AuditEntry(clock.instant(), actor, action, target, ip, detail));
            } catch (RuntimeException ignored) {
                // an audit failure must never block a sign-in; the store logs its own problems
            }
        }

        private static String describe(Patch p) {
            StringBuilder out = new StringBuilder();
            append(out, p.name() != null, "name");
            append(out, p.role() != null, "role " + p.role());
            append(out, p.disabled() != null, "disabled=" + p.disabled());
            append(out, p.status() != null, "status " + p.status());
            append(out, p.password() != null, "password"); // never the value
            return out.toString();
        }

        private static void append(StringBuilder out, boolean when, String text) {
            if (when) {
                if (!out.isEmpty()) {
                    out.append(", ");
                }
                out.append(text);
            }
        }
    }

    /** A person's display name, tidied. U+0000 is removed because PostgreSQL cannot store it. */
    private static String cleanName(String name) {
        return name == null ? "" : StoredText.clean(name).trim();
    }

    /** Lowercases and trims an address for storage and lookup. */
    public static String normalize(String email) {
        return email == null ? "" : email.trim().toLowerCase(Locale.ROOT);
    }

    static String newId() {
        byte[] b = new byte[12];
        RANDOM_BYTES.nextBytes(b);
        return HexFormat.of().formatHex(b);
    }

    static String randomToken() {
        byte[] b = new byte[32];
        RANDOM_BYTES.nextBytes(b);
        return Base64.getUrlEncoder().withoutPadding().encodeToString(b);
    }

    /** The SHA-256 of a cookie token, in hex: what is stored instead of the token. */
    public static String hashToken(String token) {
        try {
            return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(token.getBytes(StandardCharsets.UTF_8)));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    private static final SecureRandom RANDOM_BYTES = new SecureRandom();
}
