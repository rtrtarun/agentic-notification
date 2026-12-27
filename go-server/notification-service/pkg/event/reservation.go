package event

import (
	"context"
	"errors"
	"time"
)

// ReservationState says what is known about an event id before it is delivered.
type ReservationState int

// The states of an event id.
const (
	// ReservationAbsent means no event has the id.
	ReservationAbsent ReservationState = iota
	// ReservationDone means the event was processed; a repeat is a duplicate.
	ReservationDone
	// ReservationInFlight means the event is being sent and its lease holds.
	ReservationInFlight
	// ReservationStale means a send never finished and its lease passed.
	ReservationStale
)

// ErrReservationDone is returned by Reserve for an event that was already processed.
var ErrReservationDone = errors.New("event already processed")

// ErrReservationHeld is returned by Reserve while another send of the event holds it.
var ErrReservationHeld = errors.New("event is reserved by another send")

// Like Exists, the id lookups below see every tenant, because an id is unique across the table.
// Complete and Release also match the event's tenant.

// WithClock sets the clock reservation leases are measured with; nil means time.Now.
func (r *InMemoryRepository) WithClock(now func() time.Time) *InMemoryRepository {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = now
	return r
}

// Lookup reports the reservation state of an event id.
func (r *InMemoryRepository) Lookup(ctx context.Context, id string) (ReservationState, error) {
	if err := ctx.Err(); err != nil {
		return ReservationAbsent, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	i := r.indexOf(id)
	switch {
	case i < 0:
		return ReservationAbsent, nil
	case !sending(r.events[i]):
		return ReservationDone, nil
	case r.stale(r.events[i]):
		return ReservationStale, nil
	}
	return ReservationInFlight, nil
}

// Reserve stores evt with the status "sending" for lease, or takes over a stale reservation.
func (r *InMemoryRepository) Reserve(ctx context.Context, evt Event, lease time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := r.indexOf(evt.ID); i >= 0 {
		switch {
		case !sending(r.events[i]):
			return ErrReservationDone
		case !r.stale(r.events[i]):
			return ErrReservationHeld
		}
		r.remove(i)
	}
	state := DecisionState{}
	if evt.DecisionState != nil {
		state = *evt.DecisionState
	}
	state.Status = DecisionSending
	evt.DecisionState = &state
	evt.CreatedAt = storedTime(evt.CreatedAt)
	r.events = append(r.events, evt)
	if r.reservedUntil == nil {
		r.reservedUntil = map[string]time.Time{}
	}
	r.reservedUntil[evt.ID] = r.clock().Add(lease)
	return nil
}

// Complete stores the final decision of a reserved event. It changes nothing unless the event
// is still "sending".
func (r *InMemoryRepository) Complete(ctx context.Context, evt Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	i := r.reservationOf(evt)
	if i < 0 {
		return nil
	}
	if evt.CreatedAt.IsZero() {
		evt.CreatedAt = r.events[i].CreatedAt
	}
	evt.CreatedAt = storedTime(evt.CreatedAt)
	evt.DecisionState = cloneState(evt.DecisionState)
	r.events[i] = evt
	delete(r.reservedUntil, evt.ID)
	return nil
}

// Release removes the reservation of an event that was not sent. It changes nothing unless the
// event is still "sending".
func (r *InMemoryRepository) Release(ctx context.Context, evt Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := r.reservationOf(evt); i >= 0 {
		r.remove(i)
	}
	return nil
}

// The helpers below need r.mu held.

func (r *InMemoryRepository) indexOf(id string) int {
	for i := range r.events {
		if r.events[i].ID == id {
			return i
		}
	}
	return -1
}

// reservationOf is the index of evt's "sending" row in evt's own tenant, or -1.
func (r *InMemoryRepository) reservationOf(evt Event) int {
	i := r.indexOf(evt.ID)
	if i < 0 || !sending(r.events[i]) || tenantOf(r.events[i]) != tenantOf(evt) {
		return -1
	}
	return i
}

func (r *InMemoryRepository) remove(i int) {
	id := r.events[i].ID
	r.events = append(r.events[:i], r.events[i+1:]...)
	delete(r.reservedUntil, id)
	delete(r.work, id)
}

func (r *InMemoryRepository) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// stale reports whether the row is a reservation whose lease has passed.
func (r *InMemoryRepository) stale(e Event) bool {
	return sending(e) && r.reservedUntil[e.ID].Before(r.clock())
}

func sending(e Event) bool {
	return e.DecisionState != nil && e.DecisionState.Status == DecisionSending
}

func tenantOf(e Event) string {
	if e.IsDefaultTenant() {
		return DefaultTenant
	}
	return e.TenantID
}
