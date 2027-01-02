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
        assertEquals(List.of("login", "login", "sso.linked", "user.provisioned"),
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
    void aLinkVerifiesTheAccountAndRemovesAnyPassword() {
        store.createUser(new Accounts.User("a", "a@corp.com", "", Accounts.ROLE_MEMBER, "", false, "active",
                java.time.Instant.now(), false));
        store.createUser(new Accounts.User("b", "b@corp.com", "", Accounts.ROLE_MEMBER, "hash", false, "active",
                java.time.Instant.now(), false));

        assertTrue(login("sa", "a@corp.com", CORP).user().emailVerified());
        assertTrue(store.userById("a").orElseThrow().emailVerified());
        login("sb", "b@corp.com", CORP);
        assertTrue(store.userById("b").orElseThrow().emailVerified());
        assertEquals("", store.userById("b").orElseThrow().passwordHash());
        assertTrue(login("sc", "c@corp.com", CORP).user().emailVerified());

        // An admin edit does not change the mark.
        accounts.updateUser("system", "b", Accounts.Patch.none().withName("B"));
        assertTrue(store.userById("b").orElseThrow().emailVerified());
    }

    @Test
    void theFirstLinkToAnAccountWithAPasswordRemovesThePasswordAndTheSessions() {
        Accounts.User ann = accounts.createUser("system", "ann@corp.com", "Ann", Accounts.ROLE_MEMBER, "a long test password");
        Accounts.Login before = accounts.login("ann@corp.com", "a long test password", "1.2.3.4");
        assertTrue(accounts.authenticate(before.token()).isPresent());

        assertEquals(ann.id(), login("sann", "ann@corp.com", CORP).user().id());

        assertTrue(accounts.authenticate(before.token()).isEmpty(), "a session from before the link must end");
        assertEquals("", store.userById(ann.id()).orElseThrow().passwordHash());
        assertThrows(AccountException.class, () -> accounts.login("ann@corp.com", "a long test password", "1.2.3.4"));
        assertEquals(1, accounts.audit(20).stream()
                .filter(e -> "sso.linked".equals(e.action()) && ann.id().equals(e.target())).count());

        // The next sign-in is not a first link: the session of the earlier sign-in stays.
        Accounts.Login second = login("sann", "ann@corp.com", CORP);
        login("sann", "ann@corp.com", CORP);
        assertTrue(accounts.authenticate(second.token()).isPresent());
    }

    @Test
    void aFailedPasswordRemovalStopsTheLink() {
        MemoryAccountStore failingStore = new MemoryAccountStore();
        Accounts.Store failingClear = (Accounts.Store) java.lang.reflect.Proxy.newProxyInstance(
                Accounts.Store.class.getClassLoader(), new Class<?>[] {Accounts.Store.class}, (proxy, method, args) -> {
                    if ("clearPassword".equals(method.getName())) {
                        throw new IllegalStateException("store down");
                    }
                    try {
                        return method.invoke(failingStore, args);
                    } catch (java.lang.reflect.InvocationTargetException e) {
                        throw e.getCause();
                    }
                });
        Accounts.Service failing = new Accounts.Service(failingClear, Duration.ofHours(1), Clock.systemUTC());
        failing.createUser("system", "cy@corp.com", "Cy", Accounts.ROLE_MEMBER, "a long test password");
        Accounts.Login before = failing.login("cy@corp.com", "a long test password", "1.2.3.4");
        assertThrows(IllegalStateException.class,
                () -> failing.loginFederated("https://idp", "scy", "cy@corp.com", true, "", CORP, "1.2.3.4"));
        assertTrue(failingStore.userByIdentity("https://idp", "scy").isEmpty());
        assertTrue(failing.authenticate(before.token()).isPresent(), "no session ends before the password is removed");
    }

    @Test
    void aDisabledOrUnapprovedAccountIsRefused() {
        Accounts.User member = accounts.createUser("system", "off@corp.com", "", Accounts.ROLE_MEMBER, "");
        accounts.updateUser("system", member.id(), Accounts.Patch.none().withDisabled(true));
        refused("s4", "off@corp.com", CORP);

        accounts.withSignup(true).signUp("wait@corp.com", "", "a long test password", "1.2.3.4");
        refused("s5", "wait@corp.com", CORP);
    }

    /** A store that fails the first {@code times} calls of one method and otherwise acts like {@code base}. */
    private static Accounts.Store failing(Accounts.Store base, String name, int times) {
        java.util.concurrent.atomic.AtomicInteger left = new java.util.concurrent.atomic.AtomicInteger(times);
        return (Accounts.Store) java.lang.reflect.Proxy.newProxyInstance(
                Accounts.Store.class.getClassLoader(), new Class<?>[] {Accounts.Store.class}, (proxy, method, args) -> {
                    if (name.equals(method.getName()) && left.getAndDecrement() > 0) {
                        throw new IllegalStateException("store down");
                    }
                    try {
                        return method.invoke(base, args);
                    } catch (java.lang.reflect.InvocationTargetException e) {
                        throw e.getCause();
                    }
                });
    }

    @Test
    void aFailedSessionEndAfterPasswordRemovalStillEndsSessionsOnTheRetry() {
        MemoryAccountStore base = new MemoryAccountStore();
        Accounts.Service svc = new Accounts.Service(failing(base, "deleteUserSessions", 1), Duration.ofHours(1), Clock.systemUTC());
        svc.createUser("system", "dee@corp.com", "Dee", Accounts.ROLE_MEMBER, "a long test password");
        Accounts.Login before = svc.login("dee@corp.com", "a long test password", "1.2.3.4");
        assertThrows(IllegalStateException.class,
                () -> svc.loginFederated("https://idp", "sdee", "dee@corp.com", true, "", CORP, "1.2.3.4"));
        assertTrue(base.userByIdentity("https://idp", "sdee").isEmpty());
        svc.loginFederated("https://idp", "sdee", "dee@corp.com", true, "", CORP, "1.2.3.4");
        assertTrue(svc.authenticate(before.token()).isEmpty(), "the old session must end on the retry");
    }

    @Test
    void theLinkEndsSessionsEvenWhenTheAccountHasNoPassword() {
        Accounts.User eve = accounts.createUser("system", "eve@corp.com", "Eve", Accounts.ROLE_MEMBER, "a long test password");
        Accounts.Login before = accounts.login("eve@corp.com", "a long test password", "1.2.3.4");
        store.clearPassword(eve.id()); // the state after a stopped link
        login("seve", "eve@corp.com", CORP);
        assertTrue(accounts.authenticate(before.token()).isEmpty(), "a session from before the link must end");
    }

    @Test
    void aLinkToADisabledAccountKeepsThePasswordAndDeniesTheLogin() {
        Accounts.User fay = accounts.createUser("system", "fay@corp.com", "Fay", Accounts.ROLE_MEMBER, "a long test password");
        accounts.updateUser("system", fay.id(), Accounts.Patch.none().withDisabled(true));
        refused("sfay", "fay@corp.com", CORP);
        assertFalse(store.userById(fay.id()).orElseThrow().passwordHash().isEmpty(), "a refused account keeps its password");
        assertTrue(store.userByIdentity("https://idp", "sfay").isEmpty(), "a refused account is not linked");
    }

    @Test
    void theAuditLineOfALinkHasNoTokenOrPassword() {
        MemoryAccountStore base = new MemoryAccountStore();
        Accounts.Service svc = new Accounts.Service(failing(base, "deleteUserSessions", 1), Duration.ofHours(1), Clock.systemUTC());
        Accounts.User gus = svc.createUser("system", "gus@corp.com", "Gus", Accounts.ROLE_MEMBER, "a long test password");
        Accounts.Login before = svc.login("gus@corp.com", "a long test password", "1.2.3.4");
        String hash = base.userById(gus.id()).orElseThrow().passwordHash();
        assertThrows(IllegalStateException.class,
                () -> svc.loginFederated("https://idp", "sgus", "gus@corp.com", true, "", CORP, "1.2.3.4"));
        svc.loginFederated("https://idp", "sgus", "gus@corp.com", true, "", CORP, "1.2.3.4");
        List<Accounts.AuditEntry> lines = svc.audit(50).stream().filter(e -> e.action().startsWith("sso.")).toList();
        assertEquals(List.of("sso.linked", "sso.link_failed"), lines.stream().map(Accounts.AuditEntry::action).toList());
        for (Accounts.AuditEntry e : lines) {
            for (String secret : List.of("a long test password", before.token(), hash, "sgus", "@")) {
                assertFalse(e.detail().contains(secret), e.action());
            }
        }
    }
}
