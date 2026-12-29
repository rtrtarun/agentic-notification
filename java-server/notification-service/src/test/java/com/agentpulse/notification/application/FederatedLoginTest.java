package com.agentpulse.notification.application;

import com.agentpulse.notification.application.Accounts.AccountException;
import com.agentpulse.notification.infrastructure.MemoryAccountStore;
import org.junit.jupiter.api.Test;

import java.time.Clock;
import java.time.Duration;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Which account a verified identity signs in to, as Go's {@code LoginFederated}. */
class FederatedLoginTest {
    private static final List<String> CORP = List.of("corp.com");

    private final MemoryAccountStore store = new MemoryAccountStore();
    private final Accounts.Service accounts = new Accounts.Service(store, Duration.ofHours(1), Clock.systemUTC());

    private Accounts.Login login(String subject, String email, List<String> domains) {
        return accounts.loginFederated("https://idp", subject, email, true, "Ann", domains, "1.2.3.4");
    }

    private void refused(String subject, String email, List<String> domains) {
        AccountException e = assertThrows(AccountException.class, () -> login(subject, email, domains));
        assertEquals(AccountException.Kind.NOT_ALLOWED, e.kind());
    }

    @Test
    void anAllowedDomainCreatesAMemberAndTheIdentityFindsItAgain() {
        Accounts.Login first = login("s1", " Ann@CORP.com ", CORP);
        assertEquals("ann@corp.com", first.user().email());
        assertEquals(Accounts.ROLE_MEMBER, first.user().role());
        assertEquals("", first.user().passwordHash());
        assertTrue(accounts.authenticate(first.token()).isPresent());

        // The account is found by the identity, even when the provider now reports another email.
        assertEquals(first.user().id(), login("s1", "changed@elsewhere.com", List.of()).user().id());
        assertEquals(List.of("login", "login", "user.provisioned"),
                accounts.audit(10).stream().map(Accounts.AuditEntry::action).toList());
    }

    @Test
    void anExistingAccountIsLinkedByEmailWithoutTheAllowList() {
        Accounts.User admin = accounts.createUser("system", "boss@other.com", "Boss", Accounts.ROLE_ADMIN, "");
        assertEquals(admin.id(), login("s2", "boss@other.com", List.of()).user().id());
        assertEquals(admin.id(), store.userByIdentity("https://idp", "s2").orElseThrow().id());
    }

    @Test
    void othersAreRefused() {
        refused("s3", "mallory@evil.com", CORP);
        refused("s3", "ann@corp.com", List.of());
        refused("s3", "", CORP);
        refused("s3", "no-at-sign", CORP);
        refused("s3", "Ann <ann@corp.com>", CORP);
        refused("", "ann@corp.com", CORP);
        assertEquals(0, store.countUsers());
    }

    @Test
    void anUnverifiedEmailNeitherLinksNorMakesAnAccount() {
        Accounts.User admin = accounts.createUser("system", "boss@corp.com", "Boss", Accounts.ROLE_ADMIN, "");
        for (String email : List.of("boss@corp.com", "new@corp.com")) {
            AccountException e = assertThrows(AccountException.class,
                    () -> accounts.loginFederated("https://idp", "s6", email, false, "", CORP, "1.2.3.4"));
            assertEquals(AccountException.Kind.NOT_ALLOWED, e.kind());
        }
        assertEquals(1, store.countUsers());
        assertTrue(store.userByIdentity("https://idp", "s6").isEmpty());

        // A linked identity signs in without the claim.
        login("s7", "boss@corp.com", CORP);
        assertEquals(admin.id(),
                accounts.loginFederated("https://idp", "s7", "", false, "", CORP, "1.2.3.4").user().id());
    }

    @Test
    void aLinkVerifiesOnlyAnAccountWithoutAPassword() {
        store.createUser(new Accounts.User("a", "a@corp.com", "", Accounts.ROLE_MEMBER, "", false, "active",
                java.time.Instant.now(), false));
        store.createUser(new Accounts.User("b", "b@corp.com", "", Accounts.ROLE_MEMBER, "hash", false, "active",
                java.time.Instant.now(), false));

        assertTrue(login("sa", "a@corp.com", CORP).user().emailVerified());
        assertTrue(store.userById("a").orElseThrow().emailVerified());
        login("sb", "b@corp.com", CORP);
        assertFalse(store.userById("b").orElseThrow().emailVerified());
        assertTrue(login("sc", "c@corp.com", CORP).user().emailVerified());

        // An admin edit does not change the mark.
        accounts.updateUser("system", "b", Accounts.Patch.none().withName("B"));
        assertFalse(store.userById("b").orElseThrow().emailVerified());
    }

    @Test
    void aDisabledOrUnapprovedAccountIsRefused() {
        Accounts.User member = accounts.createUser("system", "off@corp.com", "", Accounts.ROLE_MEMBER, "");
        accounts.updateUser("system", member.id(), Accounts.Patch.none().withDisabled(true));
        refused("s4", "off@corp.com", CORP);

        accounts.withSignup(true).signUp("wait@corp.com", "", "a long test password", "1.2.3.4");
        refused("s5", "wait@corp.com", CORP);
    }
}
