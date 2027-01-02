package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// lockPollInterval is the pause between two tries of the migration lock.
const lockPollInterval = 250 * time.Millisecond

// The lock queries take no parameter on purpose. With a parameter the driver leaves a portal open
// in the transaction, the portal keeps a snapshot, and a concurrent index build waits for it.
const (
	tryMigrationLock        = "SELECT pg_try_advisory_xact_lock(" + migrationLockID + ")"
	tryMigrationLockNoBuild = tryMigrationLock + `
		AND NOT EXISTS (SELECT 1 FROM pg_stat_progress_create_index WHERE datname = current_database())`
)

// largeTableIndex is an index on a table that grows with traffic. BuildIndexes makes it.
type largeTableIndex struct {
	name, create, drop string
}

// largeTableIndexes are the indexes that are built outside the migration transaction
// (milestone 49a), because a plain CREATE INDEX blocks writes to its table, critical events
// included, until the index is built. Put each new index on events, event_trail or
// delivery_jobs here, not in Migrate. An index here must not be unique and no query may need it
// to be correct: the service runs while it is missing.
func largeTableIndexes() []largeTableIndex {
	index := func(name, definition string) largeTableIndex {
		return largeTableIndex{
			name:   name,
			create: "CREATE INDEX CONCURRENTLY IF NOT EXISTS " + name + " ON " + definition,
			drop:   "DROP INDEX CONCURRENTLY IF EXISTS " + name,
		}
	}
	return []largeTableIndex{
		// The attribution lookup of POST /v1/feedback (latest notification of a person for a
		// task, milestone 40b-1), owned by pkg/event.
		index("events_tenant_task_idx", "events (tenant_id, recipient_id, (payload->>'taskId'), created_at DESC) WHERE recipient_id IS NOT NULL"),
		// The keyset order of the console's event pages (milestone 43b), owned by pkg/event. Ids
		// compare byte-wise (COLLATE "C"), so every database collation and the memory store give one order.
		index("events_tenant_created_id_idx", `events (tenant_id, created_at DESC, id COLLATE "C" DESC)`),
		// The inbox in SQL (milestone 43d), owned by pkg/inbox: the repeat count of an original, the
		// related events of one repository, and the newest user actions.
		index("events_merged_into_idx", "events (merged_into) WHERE merged_into IS NOT NULL"),
		index("events_repository_idx", "events (tenant_id, repository, created_at DESC)"),
		index("event_trail_at_idx", "event_trail (at DESC)"),
		// Traces, digests and integrations (milestone 43c), owned by pkg/event.
		index("events_trace_steps_idx", "events (tenant_id, trace_id, created_at) WHERE trace_id IS NOT NULL"),
		index("events_held_idx", "events (tenant_id, created_at) WHERE decision_status IN ('digest','delayed','budget_exceeded') AND merged_into IS NULL AND attention_class <> 'critical'"),
		index("events_source_idx", "events (tenant_id, source, created_at DESC)"),
		// The activity of the discovered agents (milestone 50b), read by pkg/event for pkg/agents.
		index("events_agent_idx", "events (tenant_id, agent_name, created_at DESC) WHERE agent_name IS NOT NULL"),
	}
}

// MigrateAll brings the schema up to date: MigrateLocked, then BuildIndexes.
func MigrateAll(ctx context.Context, db *sql.DB) error {
	if err := MigrateLocked(ctx, db); err != nil {
		return err
	}
	return BuildIndexes(ctx, db)
}

// BuildIndexes makes the missing indexes of the large tables with CREATE INDEX CONCURRENTLY,
// which lets writes continue. Call it after MigrateLocked. A build that stopped part way leaves
// an invalid index; BuildIndexes removes it and builds it again. It does nothing, and takes no
// lock, when every index is valid. It holds the migration lock while it builds, so one process
// builds and no other process changes the schema at the same time.
func BuildIndexes(ctx context.Context, db *sql.DB) error {
	pending, err := pendingIndexes(ctx, db)
	if err != nil || len(pending) == 0 {
		return err
	}
	// The lock holds one connection and each build uses a second one.
	if db.Stats().MaxOpenConnections == 1 {
		db.SetMaxOpenConns(2)
		defer db.SetMaxOpenConns(1)
	}
	// The transaction of the guard holds the lock. Read committed: an idle transaction then keeps no
	// snapshot, so the builds do not wait for it.
	guard, err := acquireLock(ctx, db, tryMigrationLock, "begin index build")
	if err != nil {
		return err
	}
	defer guard.Rollback() //nolint:errcheck // no-op after Commit

	// A long build must not end the idle transaction that holds the lock.
	if _, err := guard.ExecContext(ctx, `SET LOCAL idle_in_transaction_session_timeout = 0`); err != nil {
		return fmt.Errorf("prepare index build: %w", err)
	}
	// Read the state again: a different process can have built the indexes while this one waited.
	if pending, err = pendingIndexes(ctx, db); err != nil {
		return err
	}
	for _, index := range pending {
		if index.invalid {
			if _, err := db.ExecContext(ctx, index.drop); err != nil {
				return fmt.Errorf("drop invalid index %s: %w", index.name, err)
			}
		}
		if _, err := db.ExecContext(ctx, index.create); err != nil {
			return fmt.Errorf("build index %s: %w", index.name, err)
		}
	}
	if err := guard.Commit(); err != nil {
		return fmt.Errorf("end index build: %w", err)
	}
	return nil
}

// pendingIndex is a large-table index that must be built. invalid is true when a failed build
// left an unusable index under its name.
type pendingIndex struct {
	largeTableIndex
	invalid bool
}

// pendingIndexes lists the indexes that are missing or invalid. It leaves out an invalid index
// that a server process still builds, for example after its client disconnected.
func pendingIndexes(ctx context.Context, db *sql.DB) ([]pendingIndex, error) {
	const state = `SELECT i.indisvalid,
			EXISTS (SELECT 1 FROM pg_stat_progress_create_index p WHERE p.index_relid = i.indexrelid)
		FROM pg_index i WHERE i.indexrelid = to_regclass($1)`
	var pending []pendingIndex
	for _, index := range largeTableIndexes() {
		var valid, building bool
		err := db.QueryRowContext(ctx, state, index.name).Scan(&valid, &building)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			pending = append(pending, pendingIndex{largeTableIndex: index})
		case err != nil:
			return nil, fmt.Errorf("read the state of index %s: %w", index.name, err)
		case !valid && !building:
			pending = append(pending, pendingIndex{largeTableIndex: index, invalid: true})
		}
	}
	return pending, nil
}

// acquireLock runs query, which tries the migration advisory lock, until it answers true. It returns
// the transaction that holds the lock; the lock ends with that transaction. beginMessage names the
// step in the error when the transaction cannot begin.
//
// Each try runs in a transaction of its own, and a try that fails ends its transaction before the
// pause. A transaction that stays open while it waits would be a fault: CREATE INDEX CONCURRENTLY
// waits for the end of every transaction that runs a statement when the build takes its snapshots,
// and the waiting transaction waits for the lock that the build holds. Both would wait until the
// context ends.
func acquireLock(ctx context.Context, db Beginner, query, beginMessage string) (*sql.Tx, error) {
	ticker := time.NewTicker(lockPollInterval)
	defer ticker.Stop()
	for {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", beginMessage, err)
		}
		var locked bool
		err = tx.QueryRowContext(ctx, query).Scan(&locked)
		if err == nil && locked {
			return tx, nil
		}
		// The lock is not free, or the query failed. Either way this transaction ends here, which
		// also gives back a lock that the query took when a build was running.
		_ = tx.Rollback()
		if err != nil {
			return nil, fmt.Errorf("acquire migration lock: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("acquire migration lock: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}
