package com.agentpulse.notification.infrastructure;

import com.agentpulse.notification.application.Digests;
import org.junit.jupiter.api.Test;

import java.time.Instant;
import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;

/** The memory digest store lists in the same order as the PostgreSQL store. */
class MemoryDigestStoreTest {
    private static Digests.Digest digest(String id, String userId, Instant createdAt) {
        return new Digests.Digest(id, createdAt, createdAt, "", 0, "t", "s", List.of(), List.of(), "heuristic", userId, "", "", createdAt);
    }

    @Test
    void digestsWithTheSameCreationTimeAreListedByIdLargestFirstAndNewestTimeFirst() {
        DigestStores.Memory store = new DigestStores.Memory();
        Instant at = Instant.parse("2100-01-01T00:00:00Z");
        // Out of order ids, so neither the insertion order nor its reverse gives the answer.
        for (String id : List.of("b", "c", "a")) {
            store.add(digest(id, "", at));
        }
        store.add(digest("z-older", "", at.minusSeconds(60)));
        store.add(digest("personal", "user-1", at.plusSeconds(60)));
        List<String> ids = store.list(0).stream().map(Digests.Digest::id).toList();
        assertEquals(List.of("c", "b", "a", "z-older"), ids);
        assertEquals(List.of("c", "b"), store.list(2).stream().map(Digests.Digest::id).toList());
    }
}
