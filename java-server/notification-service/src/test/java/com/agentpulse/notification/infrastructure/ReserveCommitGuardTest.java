package com.agentpulse.notification.infrastructure;

import org.junit.jupiter.api.Test;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Decision A5: exactly one side wins, the caller who stops waiting or the writer who commits. */
class ReserveCommitGuardTest {
    @Test
    void theStatesAreExactlyPendingCommittingAbandoned() {
        assertEquals("[PENDING, COMMITTING, ABANDONED]", java.util.Arrays.toString(ReserveCommitGuard.State.values()));
    }

    @Test
    void aNewGuardIsPending() {
        assertEquals(ReserveCommitGuard.State.PENDING, new ReserveCommitGuard().state());
    }

    @Test
    void theWriterWinsWhenItCommitsFirst() {
        ReserveCommitGuard guard = new ReserveCommitGuard();
        assertTrue(guard.tryCommit());
        assertEquals(ReserveCommitGuard.State.COMMITTING, guard.state());
        assertFalse(guard.tryAbandon());
        assertEquals(ReserveCommitGuard.State.COMMITTING, guard.state());
    }

    @Test
    void theCallerWinsWhenItAbandonsFirst() {
        ReserveCommitGuard guard = new ReserveCommitGuard();
        assertTrue(guard.tryAbandon());
        assertEquals(ReserveCommitGuard.State.ABANDONED, guard.state());
        assertFalse(guard.tryCommit());
        assertEquals(ReserveCommitGuard.State.ABANDONED, guard.state());
    }
}
