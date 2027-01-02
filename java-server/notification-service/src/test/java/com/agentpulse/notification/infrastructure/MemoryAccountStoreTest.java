package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Accounts;
import com.agentpulse.notification.application.Accounts.User;
import org.junit.jupiter.api.Test;

import java.time.Instant;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;

/** The in-memory account store keeps the token rules of the shared contract. */
class MemoryAccountStoreTest {
    private final MemoryAccountStore store = new MemoryAccountStore();
    private final AtomicInteger count = new AtomicInteger();

    private User fresh() {
        int n = count.incrementAndGet();
        User user = new User("mem-" + n, "mem" + n + "@example.test", "", "member", "hash", false, "active", Instant.now());
        store.createUser(user);
        return user;
    }

    @Test
    void theTokenMethodsKeepTheSharedRules() {
        AccountTokenContract.run(store, "mem-", this::fresh);
    }

    @Test
    void setPasswordChangesOnlyTheHash() {
        AccountTokenContract.setPassword(store, fresh());
    }

    @Test
    void aTokenHashIsTheHexSha256LikeGo() {
        assertEquals("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", Accounts.hashToken("abc"));
    }
}
