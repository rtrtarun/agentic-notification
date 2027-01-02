package com.agentpulse.notification.infrastructure;

import java.util.concurrent.atomic.AtomicReference;

/**
 * Decides who owns the end of one reservation (decision A5). The writer commits only while the caller still waits. One
 * atomic value lets exactly one side win: the writer moves PENDING to COMMITTING, or the caller moves PENDING to
 * ABANDONED. After ABANDONED the writer rolls back and leaves no row.
 */
final class ReserveCommitGuard {
    /** The states of one reservation. */
    enum State { PENDING, COMMITTING, ABANDONED }

    private final AtomicReference<State> state = new AtomicReference<>(State.PENDING);

    /** The writer calls this before the commit. It returns true if the caller still waits. */
    boolean tryCommit() {
        return state.compareAndSet(State.PENDING, State.COMMITTING);
    }

    /** The caller calls this when it stops its wait. It returns false if the commit already started. */
    boolean tryAbandon() {
        return state.compareAndSet(State.PENDING, State.ABANDONED);
    }

    State state() {
        return state.get();
    }
}
