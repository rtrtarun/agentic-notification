package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Accounts;
import com.agentpulse.notification.application.Accounts.AccountException;
import com.agentpulse.notification.application.Accounts.AuditEntry;
import com.agentpulse.notification.application.Accounts.Session;
import com.agentpulse.notification.application.Accounts.User;
import com.zaxxer.hikari.HikariDataSource;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

import java.sql.Connection;
import java.sql.Statement;
import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

/**
 * The account store against a real PostgreSQL the Go service migrated (including {@code users.status}). Set
 * TEST_DATABASE_URL; without it the tests are skipped. They use their own rows and remove them afterwards.
 */
class PostgresAccountStoreTest {
    private static HikariDataSource source;
    private static final String RUN = UUID.randomUUID().toString().substring(0, 8);
    private static final Instant NOW = Instant.now().truncatedTo(ChronoUnit.MILLIS);

    @BeforeAll
    static void connect() {
        String url = System.getenv("TEST_DATABASE_URL");
        assumeTrue(url != null && !url.isEmpty(), "TEST_DATABASE_URL not set; skipping the PostgreSQL tests");
        source = Database.connect(url);
        Database.waitForSchema(source, Duration.ofSeconds(10));
    }

    @AfterAll
    static void clean() throws Exception {
        if (source != null) {
            try (Connection c = source.getConnection(); Statement s = c.createStatement()) {
                s.execute("DELETE FROM users WHERE email LIKE '%@java-" + RUN + ".test'");
                s.execute("DELETE FROM audit_log WHERE actor LIKE '%@java-" + RUN + ".test'");
            }
            source.close();
        }
    }

    private static User user(String name, String status) {
        return new User("java-" + RUN + "-" + name, name + "@java-" + RUN + ".test", name, "member", "hash", false, status, NOW);
    }

    @Test
    void clearPasswordChangesNothingElse() {
        PostgresAccountStore store = new PostgresAccountStore(source);
        User ann = user("clear", Accounts.STATUS_ACTIVE);
        store.createUser(ann);
        store.setEmailVerified(ann.id());
        store.clearPassword(ann.id());
        User read = store.userById(ann.id()).orElseThrow();
        assertEquals("", read.passwordHash());
        assertEquals(ann.email(), read.email());
        assertEquals(ann.name(), read.name());
        assertEquals(ann.role(), read.role());
        assertEquals(ann.status(), read.status());
        assertEquals(ann.disabled(), read.disabled());
        assertTrue(read.emailVerified());
        assertThrows(AccountException.class, () -> store.clearPassword("java-" + RUN + "-missing"));
    }

    @Test
    void usersKeepTheirStatusAndApprovalPersists() {
        PostgresAccountStore store = new PostgresAccountStore(source);
        User pending = user("pending", Accounts.STATUS_PENDING);
        store.createUser(pending);
        User read = store.userByEmail(pending.email()).orElseThrow();
        assertEquals(Accounts.STATUS_PENDING, read.status());
        assertFalse(read.active());
        assertEquals(pending.id(), store.userById(pending.id()).orElseThrow().id());

        store.updateUser(new User(read.id(), read.email(), "Renamed", read.role(), read.passwordHash(), false, Accounts.STATUS_ACTIVE, read.createdAt()));
        User approved = store.userById(pending.id()).orElseThrow();
        assertTrue(approved.active());
        assertEquals("Renamed", approved.name());
        assertTrue(store.listUsers().stream().anyMatch(u -> u.id().equals(pending.id())));
    }

    @Test
    void anEmptyStatusIsStoredAsActiveAndADuplicateEmailIsRefused() {
        PostgresAccountStore store = new PostgresAccountStore(source);
        User legacy = user("legacy", "");
        store.createUser(legacy);
        assertEquals(Accounts.STATUS_ACTIVE, store.userById(legacy.id()).orElseThrow().status());
        AccountException dup = assertThrows(AccountException.class, () -> store.createUser(new User("other-" + RUN, legacy.email(), "", "member", "", false, "active", NOW)));
        assertEquals(AccountException.Kind.EMAIL_TAKEN, dup.kind());
        assertThrows(AccountException.class, () -> store.updateUser(user("ghost", "active")));
    }

    @Test
    void sessionsCanBeFoundAndEndedAndAuditIsNewestFirst() {
        PostgresAccountStore store = new PostgresAccountStore(source);
        User member = user("session", Accounts.STATUS_ACTIVE);
        store.createUser(member);
        Session live = new Session(Accounts.hashToken("live-" + RUN), member.id(), "csrf", NOW.plus(1, ChronoUnit.HOURS), NOW);
        Session old = new Session(Accounts.hashToken("old-" + RUN), member.id(), "csrf", NOW.minus(1, ChronoUnit.HOURS), NOW.minus(2, ChronoUnit.HOURS));
        store.createSession(live);
        store.createSession(old);
        assertTrue(store.sessionByHash(live.hash()).isPresent());
        store.deleteExpiredSessions(NOW);
        assertTrue(store.sessionByHash(old.hash()).isEmpty());
        store.deleteSession(live.hash());
        assertTrue(store.sessionByHash(live.hash()).isEmpty());
        store.createSession(live);
        store.deleteUserSessions(member.id());
        assertTrue(store.sessionByHash(live.hash()).isEmpty());

        store.addAudit(new AuditEntry(NOW, member.email(), "first", "", "", ""));
        store.addAudit(new AuditEntry(NOW.plusSeconds(1), member.email(), "second", "t", "1.2.3.4", "d"));
        assertEquals("second", store.listAudit(2).get(0).action());
        assertTrue(store.countUsers() >= 1);
        assertTrue(store.countActiveAdmins() >= 0);
    }

    @Test
    void anIdentityIsLinkedFoundAndMovedByASecondLink() {
        PostgresAccountStore store = new PostgresAccountStore(source);
        User first = user("sso-one", Accounts.STATUS_ACTIVE);
        User second = user("sso-two", Accounts.STATUS_ACTIVE);
        store.createUser(first);
        store.createUser(second);
        String issuer = "https://idp.java-" + RUN + ".test";
        assertTrue(store.userByIdentity(issuer, "s").isEmpty());
        store.linkIdentity(first.id(), issuer, "s");
        assertEquals(first.id(), store.userByIdentity(issuer, "s").orElseThrow().id());
        store.linkIdentity(second.id(), issuer, "s");
        assertEquals(second.id(), store.userByIdentity(issuer, "s").orElseThrow().id());

        Accounts.Service service = new Accounts.Service(store, Duration.ofHours(1), Clock.systemUTC());
        String email = "new-sso@java-" + RUN + ".test";
        Accounts.Login login = service.loginFederated(issuer, "new", email, true, "New",
                java.util.List.of("java-" + RUN + ".test"), "10.0.0.1");
        assertEquals(email, store.userByIdentity(issuer, "new").orElseThrow().email());
        assertTrue(service.authenticate(login.token()).isPresent());
        assertTrue(store.userById(login.user().id()).orElseThrow().emailVerified());

        User unverified = new User("java-" + RUN + "-unverified", "unverified@java-" + RUN + ".test", "", "member", "",
                false, Accounts.STATUS_ACTIVE, NOW, false);
        store.createUser(unverified);
        store.updateUser(new User(unverified.id(), unverified.email(), "Renamed", "member", "", false,
                Accounts.STATUS_ACTIVE, NOW));
        assertFalse(store.userByEmail(unverified.email()).orElseThrow().emailVerified(), "an edit keeps the mark");
        store.setEmailVerified(unverified.id());
        assertTrue(store.userById(unverified.id()).orElseThrow().emailVerified());
        assertThrows(AccountException.class, () -> store.setEmailVerified("nobody-" + RUN));
    }

    @Test
    void aWholeSignUpAndApprovalWorksAgainstTheDatabase() {
        PostgresAccountStore store = new PostgresAccountStore(source);
        Accounts.Service service = new Accounts.Service(store, Duration.ofHours(1), Clock.systemUTC()).withSignup(true);
        String email = "flow@java-" + RUN + ".test";
        service.signUp(email, "Flow", "correct horse battery", "10.0.0.1");
        assertEquals(Accounts.AccountException.Kind.PENDING_APPROVAL,
                assertThrows(AccountException.class, () -> service.login(email, "correct horse battery", "10.0.0.1")).kind());
        User u = store.userByEmail(email).orElseThrow();
        service.updateUser("tester@java-" + RUN + ".test", u.id(), Accounts.Patch.none().withStatus(Accounts.STATUS_ACTIVE));
        assertTrue(service.login(email, "correct horse battery", "10.0.0.1").user().active());
    }

    @Test
    void theTokenMethodsKeepTheSharedRules() {
        PostgresAccountStore store = new PostgresAccountStore(source);
        int[] count = {0};
        AccountTokenContract.run(store, "java-" + RUN + "-tok-", () -> {
            User u = user("token" + count[0]++, Accounts.STATUS_ACTIVE);
            store.createUser(u);
            return u;
        });
    }

    @Test
    void setPasswordChangesOnlyTheHash() {
        PostgresAccountStore store = new PostgresAccountStore(source);
        User u = user("setpass", Accounts.STATUS_ACTIVE);
        store.createUser(u);
        AccountTokenContract.setPassword(store, u);
    }

    @Test
    void twoReplicasUsingOneTokenAtTheSameTimeHaveExactlyOneWinner() throws Exception {
        PostgresAccountStore one = new PostgresAccountStore(source);
        PostgresAccountStore two = new PostgresAccountStore(source);
        User u = user("race", Accounts.STATUS_ACTIVE);
        one.createUser(u);
        String hash = Accounts.hashToken("race-" + RUN);
        one.issueToken(new Accounts.TokenIssue(new Accounts.Token(hash, u.id(), Accounts.PURPOSE_RESET_PASSWORD,
                NOW.plusSeconds(600), NOW), NOW.minusSeconds(3600), 3, true));
        java.util.concurrent.ExecutorService pool = java.util.concurrent.Executors.newFixedThreadPool(2);
        try {
            java.util.concurrent.CountDownLatch go = new java.util.concurrent.CountDownLatch(1);
            java.util.List<java.util.concurrent.Future<Boolean>> results = new java.util.ArrayList<>();
            for (PostgresAccountStore store : java.util.List.of(one, two)) {
                results.add(pool.submit(() -> {
                    go.await();
                    return store.consumeToken(hash, Accounts.PURPOSE_RESET_PASSWORD, NOW.plusSeconds(1)).isPresent();
                }));
            }
            go.countDown();
            int winners = 0;
            for (java.util.concurrent.Future<Boolean> r : results) {
                winners += r.get() ? 1 : 0;
            }
            assertEquals(1, winners);
        } finally {
            pool.shutdownNow();
        }
    }

    @Test
    void aWholeResetAndVerificationWorkAgainstTheDatabase() throws Exception {
        PostgresAccountStore store = new PostgresAccountStore(source);
        java.util.concurrent.BlockingQueue<String> mails = new java.util.concurrent.LinkedBlockingQueue<>();
        com.agentpulse.notification.application.MailSender sender =
                new com.agentpulse.notification.application.MailSender((to, subject, text) -> mails.add(text));
        Accounts.Service service = new Accounts.Service(store, Duration.ofHours(1), Clock.systemUTC()).withSignup(true)
                .withAccountMail(sender, "https://console.java-" + RUN + ".test", true);
        String email = "links@java-" + RUN + ".test";
        String password = "correct horse battery";
        try {
            service.signUp(email, "Links", password, "10.0.0.2");
            assertFalse(store.userByEmail(email).orElseThrow().emailVerified());
            String verifyMail = mails.poll(5, java.util.concurrent.TimeUnit.SECONDS);
            assertTrue(verifyMail != null && verifyMail.contains("/#/verify-email?token="));
            service.verify(tokenOf(verifyMail), "10.0.0.2");
            assertTrue(store.userByEmail(email).orElseThrow().emailVerified());

            service.requestReset(email, "10.0.0.2");
            String resetMail = mails.poll(5, java.util.concurrent.TimeUnit.SECONDS);
            assertTrue(resetMail != null && resetMail.contains("/#/reset-password?token="));
            service.confirmReset(tokenOf(resetMail), "another long password", "10.0.0.2");
            assertEquals(AccountException.Kind.INVALID_LINK, assertThrows(AccountException.class,
                    () -> service.confirmReset(tokenOf(resetMail), "another long password", "10.0.0.2")).kind());
            assertEquals(AccountException.Kind.PENDING_APPROVAL, assertThrows(AccountException.class,
                    () -> service.login(email, "another long password", "10.0.0.2")).kind());
        } finally {
            sender.close();
        }
    }

    private static String tokenOf(String mail) {
        int at = mail.indexOf("?token=") + "?token=".length();
        int end = mail.indexOf('\n', at);
        return mail.substring(at, end < 0 ? mail.length() : end).trim();
    }
}
