package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Accounts.AccountException;
import com.agentpulse.notification.application.Accounts.AccountException.Kind;
import com.agentpulse.notification.application.Accounts.User;
import com.agentpulse.notification.infrastructure.MemoryAccountStore;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.util.List;
import java.util.concurrent.BlockingQueue;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Password reset and email verification (milestone 47b): the same rules as the Go service's {@code pkg/auth}. */
class AccountLinksTest {
    private static final String PASSWORD = "correct horse battery";
    private static final String NEW_PASSWORD = "a brand new password";
    private static final String CONSOLE = "https://console.example.test";
    private static final String IP = "203.0.113.7";

    private record Mail(String to, String subject, String text) {
        /** The token in the link of the mail. */
        String token() {
            int at = text.indexOf("?token=");
            int end = text.indexOf('\n', at);
            return text.substring(at + "?token=".length(), end < 0 ? text.length() : end).trim();
        }
    }

    /** A clock the test can move. */
    private static final class MovingClock extends Clock {
        private volatile Instant now = Instant.parse("2026-06-01T09:00:00Z");

        @Override public java.time.ZoneId getZone() { return ZoneOffset.UTC; }
        @Override public Clock withZone(java.time.ZoneId zone) { return this; }
        @Override public Instant instant() { return now; }
        void advance(Duration d) { now = now.plus(d); }
    }

    private final MovingClock clock = new MovingClock();
    private final MemoryAccountStore store = new MemoryAccountStore();
    private final BlockingQueue<Mail> outbox = new LinkedBlockingQueue<>();
    private final List<MailSender> senders = new java.util.ArrayList<>();

    @AfterEach
    void close() {
        senders.forEach(MailSender::close);
    }

    private Accounts.Service service(boolean requireVerification) {
        return service(requireVerification, (to, subject, text) -> outbox.add(new Mail(to, subject, text)));
    }

    private Accounts.Service service(boolean requireVerification, Ports.Mailer mailer) {
        MailSender sender = new MailSender(mailer);
        senders.add(sender);
        return new Accounts.Service(store, Duration.ofHours(1), clock).withSignup(true)
                .withAccountMail(sender, CONSOLE + "/#/ignored", requireVerification);
    }

    private Mail next() throws InterruptedException {
        Mail mail = outbox.poll(5, TimeUnit.SECONDS);
        assertTrue(mail != null, "no mail arrived");
        return mail;
    }

    /** Waits until the sender has handled every job that was queued before this call. */
    private void settle(Accounts.Service accounts) throws InterruptedException {
        CountDownLatch done = new CountDownLatch(1);
        senders.get(senders.size() - 1).enqueue("test", done::countDown);
        assertTrue(done.await(5, TimeUnit.SECONDS));
    }

    private static Kind kindOf(Runnable r) {
        return assertThrows(AccountException.class, r::run).kind();
    }

    private User admin(Accounts.Service accounts, String email, String password) {
        return accounts.createUser("admin", email, "Ann", Accounts.ROLE_MEMBER, password);
    }

    // ---- the settings -----------------------------------------------------------------------------------------

    @Test
    void withoutASenderBothFeaturesAreOff() {
        Accounts.Service accounts = new Accounts.Service(store, Duration.ofHours(1), clock).withSignup(true);
        assertFalse(accounts.passwordResetEnabled());
        assertFalse(accounts.verificationRequired());
        assertEquals(Kind.RESET_UNAVAILABLE, kindOf(() -> accounts.requestReset("a@b.test", IP)));
        assertEquals(Kind.RESET_UNAVAILABLE, kindOf(() -> accounts.confirmReset("t", NEW_PASSWORD, IP)));
        assertEquals(Kind.VERIFICATION_OFF, kindOf(() -> accounts.requestVerification("a@b.test", IP)));
        assertEquals(Kind.VERIFICATION_OFF, kindOf(() -> accounts.verify("t", IP)));
        assertEquals(0, accounts.drainMail(Duration.ofSeconds(1)));
    }

    @Test
    void withoutAConsoleAddressBothFeaturesAreOff() {
        Accounts.Service accounts = new Accounts.Service(store, Duration.ofHours(1), clock)
                .withAccountMail(new MailSender((to, s, t) -> { }), "", true);
        assertFalse(accounts.passwordResetEnabled());
        assertFalse(accounts.verificationRequired(), "required needs a console address too");
    }

    @Test
    void verificationIsOffUnlessAskedFor() {
        Accounts.Service accounts = service(false);
        assertTrue(accounts.passwordResetEnabled());
        assertFalse(accounts.verificationRequired());
        assertEquals(Kind.VERIFICATION_OFF, kindOf(() -> accounts.verify("t", IP)));
    }

    // ---- password reset ---------------------------------------------------------------------------------------

    @Test
    void aResetLinkSetsTheNewPasswordEndsSessionsAndWorksOnce() throws Exception {
        Accounts.Service accounts = service(false);
        User ann = admin(accounts, "ann@corp.test", PASSWORD);
        String cookie = accounts.login("ann@corp.test", PASSWORD, IP).token();
        assertTrue(accounts.authenticate(cookie).isPresent());

        accounts.requestReset("  ANN@corp.test ", IP);
        Mail mail = next();
        assertEquals("ann@corp.test", mail.to());
        assertEquals("Reset your password", mail.subject());
        assertTrue(mail.text().contains(CONSOLE + "/#/reset-password?token="), "the token is in the fragment: " + mail.text());
        assertFalse(mail.text().contains("ignored"), "the fragment of the console address is removed");

        accounts.confirmReset(mail.token(), NEW_PASSWORD, IP);
        assertTrue(accounts.authenticate(cookie).isEmpty(), "every session of the person ends");
        assertEquals(Kind.INVALID_CREDENTIALS, kindOf(() -> accounts.login("ann@corp.test", PASSWORD, IP)));
        assertEquals("ann@corp.test", accounts.login("ann@corp.test", NEW_PASSWORD, IP).user().email());
        assertEquals(Kind.INVALID_LINK, kindOf(() -> accounts.confirmReset(mail.token(), NEW_PASSWORD, IP)), "a second use fails");

        Accounts.AuditEntry entry = accounts.audit(10).stream().filter(e -> "password_reset".equals(e.action())).findFirst().orElseThrow();
        assertEquals(ann.id(), entry.target());
        assertEquals("", entry.detail(), "the detail holds no address");
    }

    @Test
    void theAnswerIsTheSameForEveryKindOfAccountAndOnlyTwoGetMail() throws Exception {
        Accounts.Service accounts = service(false);
        admin(accounts, "active@corp.test", PASSWORD);
        User disabled = admin(accounts, "disabled@corp.test", PASSWORD);
        accounts.updateUser("admin", disabled.id(), Accounts.Patch.none().withDisabled(true));
        accounts.signUp("pending@corp.test", "P", PASSWORD, IP);
        accounts.signUp("rejected@corp.test", "R", PASSWORD, IP);
        accounts.updateUser("admin", accounts.users().stream().filter(u -> u.email().startsWith("rejected")).findFirst().orElseThrow().id(),
                Accounts.Patch.none().withStatus(Accounts.STATUS_REJECTED));
        admin(accounts, "sso@corp.test", ""); // no password: single sign-on only

        for (String email : List.of("unknown@corp.test", "active@corp.test", "disabled@corp.test", "pending@corp.test",
                "rejected@corp.test", "sso@corp.test")) {
            accounts.requestReset(email, IP); // the same answer: no exception, nothing returned
        }
        settle(accounts);
        List<String> sent = outbox.stream().map(Mail::to).sorted().toList();
        assertEquals(List.of("active@corp.test", "pending@corp.test"), sent,
                "a pending account can reset (owner decision C1); the others get nothing");
    }

    @Test
    void aResetOfAPendingAccountVerifiesItButKeepsItPending() throws Exception {
        Accounts.Service accounts = service(true);
        accounts.signUp("squat@corp.test", "S", PASSWORD, IP);
        next(); // the verification mail of the sign-up
        accounts.requestReset("squat@corp.test", IP);
        Mail reset = next();
        accounts.confirmReset(reset.token(), NEW_PASSWORD, IP);
        User read = store.userByEmail("squat@corp.test").orElseThrow();
        assertTrue(read.emailVerified());
        assertEquals(Accounts.STATUS_PENDING, read.status(), "an admin approval stays necessary");
        assertEquals(Kind.PENDING_APPROVAL, kindOf(() -> accounts.login("squat@corp.test", NEW_PASSWORD, IP)));
        assertEquals(Kind.INVALID_CREDENTIALS, kindOf(() -> accounts.login("squat@corp.test", PASSWORD, IP)),
                "the first password no longer works");
    }

    @Test
    void aWeakPasswordKeepsTheTokenUsable() throws Exception {
        Accounts.Service accounts = service(false);
        admin(accounts, "ann@corp.test", PASSWORD);
        accounts.requestReset("ann@corp.test", IP);
        Mail mail = next();
        assertEquals(Kind.WEAK_PASSWORD, kindOf(() -> accounts.confirmReset(mail.token(), "short", IP)));
        accounts.confirmReset(mail.token(), NEW_PASSWORD, IP);
    }

    @Test
    void anUnknownEmptyExpiredAndWrongPurposeTokenAllGiveTheSameRefusal() throws Exception {
        Accounts.Service accounts = service(true);
        admin(accounts, "ann@corp.test", PASSWORD);
        assertEquals("this link is invalid or has expired",
                assertThrows(AccountException.class, () -> accounts.confirmReset("unknown", NEW_PASSWORD, IP)).getMessage());
        assertEquals(Kind.INVALID_LINK, kindOf(() -> accounts.confirmReset("", NEW_PASSWORD, IP)));
        assertEquals(Kind.INVALID_LINK, kindOf(() -> accounts.confirmReset(null, NEW_PASSWORD, IP)));
        assertEquals(Kind.INVALID_LINK, kindOf(() -> accounts.verify("unknown", IP)));

        accounts.requestReset("ann@corp.test", IP);
        Mail reset = next();
        assertEquals(Kind.INVALID_LINK, kindOf(() -> accounts.verify(reset.token(), IP)), "a reset token does not verify");
        clock.advance(Accounts.Service.RESET_TOKEN_TTL.plusSeconds(1));
        assertEquals(Kind.INVALID_LINK, kindOf(() -> accounts.confirmReset(reset.token(), NEW_PASSWORD, IP)));
    }

    @Test
    void aNewResetLinkVoidsTheEarlierOne() throws Exception {
        Accounts.Service accounts = service(false);
        admin(accounts, "ann@corp.test", PASSWORD);
        accounts.requestReset("ann@corp.test", IP);
        Mail first = next();
        clock.advance(Duration.ofSeconds(1));
        accounts.requestReset("ann@corp.test", IP);
        Mail second = next();
        assertEquals(Kind.INVALID_LINK, kindOf(() -> accounts.confirmReset(first.token(), NEW_PASSWORD, IP)));
        accounts.confirmReset(second.token(), NEW_PASSWORD, IP);
    }

    @Test
    void anAccountGetsAtMostThreeMailsOfOnePurposeInAnHourAndTheCapIsSilent() throws Exception {
        Accounts.Service accounts = service(false);
        admin(accounts, "ann@corp.test", PASSWORD);
        for (int i = 0; i < 5; i++) {
            accounts.requestReset("ann@corp.test", IP); // the answer never changes
            clock.advance(Duration.ofSeconds(1));
        }
        settle(accounts);
        assertEquals(Accounts.Service.MAILS_PER_HOUR, outbox.size());
        outbox.clear();
        clock.advance(Duration.ofHours(1));
        accounts.requestReset("ann@corp.test", IP);
        next();
    }

    @Test
    void theLinkLimitsCountEachClientAddressAndStopAtTwentyRequests() {
        Accounts.Service accounts = service(false);
        for (int i = 0; i < 20; i++) {
            accounts.requestReset("nobody@corp.test", IP);
        }
        assertEquals(Kind.TOO_MANY_REQUESTS, kindOf(() -> accounts.requestReset("nobody@corp.test", IP)));
        accounts.requestReset("nobody@corp.test", "198.51.100.9"); // another address has its own limit
        for (int i = 0; i < 20; i++) {
            assertEquals(Kind.INVALID_LINK, kindOf(() -> accounts.confirmReset("unknown", NEW_PASSWORD, IP)));
        }
        assertEquals(Kind.TOO_MANY_REQUESTS, kindOf(() -> accounts.confirmReset("unknown", NEW_PASSWORD, IP)));
    }

    @Test
    void theRequestAnswersBeforeTheMailIsSent() throws Exception {
        CountDownLatch release = new CountDownLatch(1);
        AtomicInteger sent = new AtomicInteger();
        Accounts.Service accounts = service(false, (to, subject, text) -> {
            try {
                release.await(10, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            sent.incrementAndGet();
        });
        admin(accounts, "ann@corp.test", PASSWORD);
        accounts.requestReset("ann@corp.test", IP); // returns while the mailer still waits
        assertEquals(0, sent.get());
        release.countDown();
        settle(accounts);
        assertEquals(1, sent.get());
    }

    @Test
    void aVeryLongAddressGetsNoMail() throws Exception {
        Accounts.Service accounts = service(true);
        accounts.requestReset("a".repeat(400) + "@corp.test", IP);
        accounts.requestVerification("a".repeat(400) + "@corp.test", IP);
        settle(accounts);
        assertTrue(outbox.isEmpty());
    }

    @Test
    void aFailingMailerNeverStopsTheSenderOrTheRequest() throws Exception {
        AtomicInteger calls = new AtomicInteger();
        Accounts.Service accounts = service(false, (to, subject, text) -> {
            calls.incrementAndGet();
            throw new Ports.PortException("smtp down for ann@corp.test", null);
        });
        admin(accounts, "ann@corp.test", PASSWORD);
        accounts.requestReset("ann@corp.test", IP);
        settle(accounts);
        assertEquals(1, calls.get());
        accounts.requestReset("ann@corp.test", IP);
        settle(accounts);
        assertEquals(2, calls.get(), "the sender keeps running after a failure");
    }

    @Test
    void aFullQueueDropsTheMailAndASenderThatIsClosedTakesNoMore() throws Exception {
        CountDownLatch release = new CountDownLatch(1);
        CountDownLatch started = new CountDownLatch(1);
        AtomicInteger sent = new AtomicInteger();
        MailSender sender = new MailSender((to, subject, text) -> sent.incrementAndGet(), 1);
        senders.add(sender);
        sender.enqueue("test", () -> {
            started.countDown();
            release.await(10, TimeUnit.SECONDS);
        });
        assertTrue(started.await(5, TimeUnit.SECONDS));
        sender.enqueue("test", () -> sender.send("a@b.test", "s", "t")); // fills the queue of one
        sender.enqueue("test", () -> sender.send("c@d.test", "s", "t")); // dropped
        release.countDown();
        assertEquals(0, sender.drain(Duration.ofSeconds(5)));
        assertEquals(1, sent.get());
        sender.enqueue("test", () -> sender.send("e@f.test", "s", "t")); // closed: dropped
        assertEquals(1, sent.get());
    }

    @Test
    void drainReportsTheMailsThatWereNotSent() throws Exception {
        CountDownLatch started = new CountDownLatch(1);
        MailSender sender = new MailSender((to, subject, text) -> { }, 5);
        senders.add(sender);
        sender.enqueue("test", () -> {
            started.countDown();
            Thread.sleep(2000);
        });
        assertTrue(started.await(5, TimeUnit.SECONDS));
        sender.enqueue("test", () -> { });
        sender.enqueue("test", () -> { });
        assertEquals(2, sender.drain(Duration.ofMillis(50)));
    }

    // ---- email verification -----------------------------------------------------------------------------------

    @Test
    void withVerificationRequiredASignUpStartsUnverifiedAndGetsALink() throws Exception {
        Accounts.Service accounts = service(true);
        accounts.signUp("new@corp.test", "New", PASSWORD, IP);
        User read = store.userByEmail("new@corp.test").orElseThrow();
        assertFalse(read.emailVerified());
        assertEquals(Accounts.STATUS_PENDING, read.status());

        Mail mail = next();
        assertEquals("Verify your email address", mail.subject());
        assertEquals("new@corp.test", mail.to());
        assertTrue(mail.text().contains(CONSOLE + "/#/verify-email?token="));
        assertTrue(mail.text().contains("48 hours"));

        accounts.verify(mail.token(), IP);
        assertTrue(store.userByEmail("new@corp.test").orElseThrow().emailVerified());
        assertEquals(Kind.INVALID_LINK, kindOf(() -> accounts.verify(mail.token(), IP)), "a second use fails");
        assertTrue(accounts.audit(10).stream().anyMatch(e -> "email_verified".equals(e.action()) && e.detail().isEmpty()));
    }

    @Test
    void anUnverifiedAccountLearnsItOnlyAfterTheRightPassword() throws Exception {
        Accounts.Service accounts = service(true);
        accounts.signUp("new@corp.test", "New", PASSWORD, IP);
        next();
        assertEquals(Kind.INVALID_CREDENTIALS, kindOf(() -> accounts.login("new@corp.test", "a wrong password here", IP)));
        assertEquals(Kind.EMAIL_NOT_VERIFIED, kindOf(() -> accounts.login("new@corp.test", PASSWORD, IP)));
        assertEquals("verify your email address before you sign in",
                assertThrows(AccountException.class, () -> accounts.login("new@corp.test", PASSWORD, IP)).getMessage());
        assertTrue(accounts.audit(10).stream().anyMatch(e -> "login.denied".equals(e.action()) && "email not verified".equals(e.detail())));
    }

    @Test
    void afterVerificationTheAccountStillWaitsForApproval() throws Exception {
        Accounts.Service accounts = service(true);
        accounts.signUp("new@corp.test", "New", PASSWORD, IP);
        accounts.verify(next().token(), IP);
        assertEquals(Kind.PENDING_APPROVAL, kindOf(() -> accounts.login("new@corp.test", PASSWORD, IP)));
    }

    @Test
    void aRejectedUnverifiedAccountGetsTheRejectedAnswer() {
        Accounts.Service accounts = service(true);
        accounts.signUp("new@corp.test", "New", PASSWORD, IP);
        User read = store.userByEmail("new@corp.test").orElseThrow();
        accounts.updateUser("admin", read.id(), Accounts.Patch.none().withStatus(Accounts.STATUS_REJECTED));
        assertEquals(Kind.ACCOUNT_REJECTED, kindOf(() -> accounts.login("new@corp.test", PASSWORD, IP)));
    }

    @Test
    void adminCreatedAndSingleSignOnAccountsCountAsVerified() {
        Accounts.Service accounts = service(true);
        User ann = admin(accounts, "ann@corp.test", PASSWORD);
        assertTrue(ann.emailVerified());
        assertEquals("ann@corp.test", accounts.login("ann@corp.test", PASSWORD, IP).user().email());
        Accounts.Login federated = accounts.loginFederated("https://idp.test", "sub-1", "sso@corp.test", true, "Sso",
                List.of("corp.test"), IP);
        assertTrue(federated.user().emailVerified());
    }

    @Test
    void verificationLinksAreSentOnlyToAccountsThatNeedThem() throws Exception {
        Accounts.Service accounts = service(true);
        admin(accounts, "verified@corp.test", PASSWORD);
        accounts.signUp("new@corp.test", "New", PASSWORD, IP);
        next();
        for (String email : List.of("unknown@corp.test", "verified@corp.test", "new@corp.test")) {
            accounts.requestVerification(email, IP);
        }
        settle(accounts);
        assertEquals(List.of("new@corp.test"), outbox.stream().map(Mail::to).toList());
    }

    @Test
    void theVerificationLimitIsSeparateFromTheResetLimit() throws Exception {
        Accounts.Service accounts = service(true);
        accounts.signUp("new@corp.test", "New", PASSWORD, IP);
        for (int i = 0; i < 6; i++) {
            accounts.requestVerification("new@corp.test", IP);
            clock.advance(Duration.ofSeconds(1));
        }
        settle(accounts);
        outbox.clear();
        accounts.requestReset("new@corp.test", IP);
        Mail reset = next();
        assertEquals("Reset your password", reset.subject(), "verification requests cannot stop a reset mail");
    }

    @Test
    void aLinkLeavesNoTokenInTheAuditLog() throws Exception {
        Accounts.Service accounts = service(false);
        admin(accounts, "ann@corp.test", PASSWORD);
        accounts.requestReset("ann@corp.test", IP);
        Mail mail = next();
        accounts.confirmReset(mail.token(), NEW_PASSWORD, IP);
        for (Accounts.AuditEntry e : accounts.audit(50)) {
            String line = e.actor() + e.action() + e.target() + e.ip() + e.detail();
            assertFalse(line.contains(mail.token()), line);
            assertFalse(line.contains(NEW_PASSWORD), line);
        }
    }
}
