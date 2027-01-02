package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Accounts;
import com.agentpulse.notification.application.Accounts.AccountException;
import com.agentpulse.notification.application.Accounts.Store;
import com.agentpulse.notification.application.Accounts.Token;
import com.agentpulse.notification.application.Accounts.TokenIssue;
import com.agentpulse.notification.application.Accounts.User;

import java.time.Duration;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.Optional;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * The rules of the token methods of an account store (milestone 47b). The memory store and the PostgreSQL store run
 * the same checks, as the Go service's {@code storeContract} does.
 */
final class AccountTokenContract {
    private static final Instant NOW = Instant.now().truncatedTo(ChronoUnit.MILLIS);

    private AccountTokenContract() {}

    private static Token token(String hash, User user, String purpose, Instant createdAt, Duration ttl) {
        return new Token(hash, user.id(), purpose, createdAt.plus(ttl), createdAt);
    }

    /** {@code fresh} gives a new account that the store already holds. {@code prefix} makes the token hashes unique. */
    static void run(Store store, String prefix, java.util.function.Supplier<User> fresh) {
        User ann = fresh.get();
        User bob = fresh.get();
        Duration hour = Duration.ofHours(1);

        // A token works one time, for its own purpose, before it expires.
        assertTrue(store.issueToken(new TokenIssue(token(prefix + "a", ann, Accounts.PURPOSE_RESET_PASSWORD, NOW, hour),
                NOW.minus(hour), 3, true)));
        assertEquals(Optional.empty(), store.consumeToken(prefix + "a", Accounts.PURPOSE_VERIFY_EMAIL, NOW), "another purpose");
        assertEquals(Optional.empty(), store.consumeToken(prefix + "unknown", Accounts.PURPOSE_RESET_PASSWORD, NOW));
        assertEquals(Optional.empty(), store.consumeToken(prefix + "a", Accounts.PURPOSE_RESET_PASSWORD, NOW.plus(hour)),
                "expired exactly now");
        assertEquals(Optional.of(ann.id()), store.consumeToken(prefix + "a", Accounts.PURPOSE_RESET_PASSWORD, NOW.plusSeconds(1)));
        assertEquals(Optional.empty(), store.consumeToken(prefix + "a", Accounts.PURPOSE_RESET_PASSWORD, NOW.plusSeconds(2)), "used");

        // A new token voids the earlier unused ones of the same account and purpose, and only those.
        store.issueToken(new TokenIssue(token(prefix + "b1", ann, Accounts.PURPOSE_RESET_PASSWORD, NOW.plusSeconds(10), hour),
                NOW.minus(hour), 10, true));
        store.issueToken(new TokenIssue(token(prefix + "v1", ann, Accounts.PURPOSE_VERIFY_EMAIL, NOW.plusSeconds(10), hour),
                NOW.minus(hour), 10, false));
        store.issueToken(new TokenIssue(token(prefix + "o1", bob, Accounts.PURPOSE_RESET_PASSWORD, NOW.plusSeconds(10), hour),
                NOW.minus(hour), 10, true));
        store.issueToken(new TokenIssue(token(prefix + "b2", ann, Accounts.PURPOSE_RESET_PASSWORD, NOW.plusSeconds(20), hour),
                NOW.minus(hour), 10, true));
        Instant later = NOW.plusSeconds(30);
        assertEquals(Optional.empty(), store.consumeToken(prefix + "b1", Accounts.PURPOSE_RESET_PASSWORD, later), "voided");
        assertEquals(Optional.of(ann.id()), store.consumeToken(prefix + "b2", Accounts.PURPOSE_RESET_PASSWORD, later));
        assertEquals(Optional.of(ann.id()), store.consumeToken(prefix + "v1", Accounts.PURPOSE_VERIFY_EMAIL, later),
                "another purpose is not voided");
        assertEquals(Optional.of(bob.id()), store.consumeToken(prefix + "o1", Accounts.PURPOSE_RESET_PASSWORD, later),
                "another account is not voided");

        // The limit counts the tokens of one purpose after the start of the window, used or not.
        Instant base = NOW.plus(1, ChronoUnit.DAYS);
        for (int i = 0; i < 3; i++) {
            assertTrue(store.issueToken(new TokenIssue(token(prefix + "l" + i, bob, Accounts.PURPOSE_VERIFY_EMAIL,
                    base.plusSeconds(i), hour), base.minus(hour), 3, false)));
        }
        assertFalse(store.issueToken(new TokenIssue(token(prefix + "l3", bob, Accounts.PURPOSE_VERIFY_EMAIL,
                base.plusSeconds(3), hour), base.minus(hour), 3, false)), "at the limit");
        assertEquals(Optional.empty(), store.consumeToken(prefix + "l3", Accounts.PURPOSE_VERIFY_EMAIL, base.plusSeconds(4)),
                "a refused token is not saved");
        assertTrue(store.issueToken(new TokenIssue(token(prefix + "l4", bob, Accounts.PURPOSE_VERIFY_EMAIL,
                base.plus(2, ChronoUnit.HOURS), hour), base.plus(1, ChronoUnit.HOURS), 3, false)), "older tokens are out of the window");
        assertTrue(store.issueToken(new TokenIssue(token(prefix + "r1", bob, Accounts.PURPOSE_RESET_PASSWORD,
                base.plusSeconds(5), hour), base.minus(hour), 1, false)), "each purpose has its own limit");

        // An unknown account cannot get a token.
        User ghost = new User(ann.id() + "-ghost", "ghost@example.test", "", "member", "", false, "active", NOW);
        assertThrows(AccountException.class, () -> store.issueToken(new TokenIssue(
                token(prefix + "g", ghost, Accounts.PURPOSE_RESET_PASSWORD, NOW, hour), NOW.minus(hour), 3, false)));

        // Stale tokens go: used or expired before the limit. Live ones stay.
        Instant far = base.plus(10, ChronoUnit.DAYS);
        store.issueToken(new TokenIssue(token(prefix + "live", ann, Accounts.PURPOSE_VERIFY_EMAIL, far, hour),
                far.minus(hour), 3, false));
        store.deleteStaleTokens(far.minusSeconds(1));
        assertEquals(Optional.empty(), store.consumeToken(prefix + "l0", Accounts.PURPOSE_VERIFY_EMAIL, base.plusSeconds(1)),
                "an old expired token is deleted");
        assertEquals(Optional.of(ann.id()), store.consumeToken(prefix + "live", Accounts.PURPOSE_VERIFY_EMAIL, far.plusSeconds(1)));
    }

    /** The password setter changes the hash and nothing else. */
    static void setPassword(Store store, User user) {
        store.setPassword(user.id(), "new-hash");
        User read = store.userById(user.id()).orElseThrow();
        assertEquals("new-hash", read.passwordHash());
        assertEquals(user.email(), read.email());
        assertEquals(user.status(), read.status());
        assertEquals(user.emailVerified(), read.emailVerified());
        assertThrows(AccountException.class, () -> store.setPassword(user.id() + "-missing", "x"));
    }
}
