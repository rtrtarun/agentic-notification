package event

import (
	"context"
	"fmt"
	"time"
)

// Lookup reports the reservation state of an event id, by the database clock.
func (r *PostgresRepository) Lookup(ctx context.Context, id string) (ReservationState, error) {
	rows, err := r.queryer.QueryContext(ctx, `
		SELECT COALESCE(decision_status, '') = 'sending', COALESCE(reserved_until < NOW(), TRUE)
		FROM events WHERE id = $1`, id)
	if err != nil {
		return ReservationAbsent, fmt.Errorf("look up event reservation: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return ReservationAbsent, fmt.Errorf("look up event reservation: %w", err)
		}
		return ReservationAbsent, nil
	}
	var isSending, expired bool
	if err := rows.Scan(&isSending, &expired); err != nil {
		return ReservationAbsent, fmt.Errorf("scan event reservation: %w", err)
	}
	switch {
	case !isSending:
		return ReservationDone, nil
	case expired:
		return ReservationStale, nil
	}
	return ReservationInFlight, nil
}

// Reserve inserts evt with the status "sending" for lease, or takes over a stale reservation, in
// one statement, so of any number of concurrent callers exactly one succeeds.
func (r *PostgresRepository) Reserve(ctx context.Context, evt Event, lease time.Duration) error {
	state := DecisionState{}
	if evt.DecisionState != nil {
		state = *evt.DecisionState
	}
	state.Status = DecisionSending
	evt.DecisionState = &state
	args, err := eventArgs(evt)
	if err != nil {
		return err
	}
	args = append(args, lease.Microseconds())
	reserved, err := r.returnsRow(ctx, `INSERT INTO events (`+insertColumns+`, reserved_until)
		VALUES (`+insertValues+`, NOW() + $26 * INTERVAL '1 microsecond')`+takeOverStale+`
		RETURNING id`, args...)
	if err != nil {
		return fmt.Errorf("reserve event: %w", err)
	}
	if reserved {
		return nil
	}
	found, err := r.Lookup(ctx, evt.ID)
	if err != nil {
		return err
	}
	if found == ReservationDone {
		return ErrReservationDone
	}
	// Held, or changed between the two statements: either way the sender retries.
	return ErrReservationHeld
}

// returnsRow runs a statement with RETURNING and reports whether it wrote a row. It reads to
// the end: an error that arrives after the row, such as a failed commit, must not be missed.
func (r *PostgresRepository) returnsRow(ctx context.Context, query string, args ...any) (bool, error) {
	rows, err := r.queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	written := false
	for rows.Next() {
		written = true
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return written, rows.Close()
}

// Complete stores the final decision of a reserved event. It changes nothing unless the event
// is still "sending".
func (r *PostgresRepository) Complete(ctx context.Context, evt Event) error {
	args, err := eventArgs(evt)
	if err != nil {
		return err
	}
	if _, err := r.queryer.ExecContext(ctx, `
		UPDATE events SET source = $2, event_type = $3, repository = $4,
			attention_class = $5, decision_status = $6, decision_reason = $7,
			decision_model_version = $8, decision_confidence = $9, decision_matched_rule = $10,
			payload = $11, dedup_key = $12, thread_id = $13, merged_into = $14, attention_state = $15,
			trace_id = $16, parent_event_id = $17, agent_name = $18,
			recipient_id = $20, idempotency_key = $21, in_app = $22, title = $23, body = $24,
			created_at = COALESCE($25, created_at), reserved_until = NULL
		WHERE id = $1 AND tenant_id = $19 AND decision_status = 'sending'`, args...); err != nil {
		return fmt.Errorf("complete event reservation: %w", err)
	}
	return nil
}

// Release deletes the reservation of an event that was not sent. It changes nothing unless the
// event is still "sending".
func (r *PostgresRepository) Release(ctx context.Context, evt Event) error {
	if _, err := r.queryer.ExecContext(ctx,
		`DELETE FROM events WHERE id = $1 AND tenant_id = $2 AND decision_status = 'sending'`,
		evt.ID, tenantOf(evt)); err != nil {
		return fmt.Errorf("release event reservation: %w", err)
	}
	return nil
}
