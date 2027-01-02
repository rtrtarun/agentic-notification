package attention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/preferences"
)

// ErrDeliveryOff means that the service cannot send a personal message now: PERSONAL_DELIVERY is
// off, or the service has no dispatcher.
var ErrDeliveryOff = errors.New("personal delivery is off")

const (
	// personalPoll is the time between two looks at the due digests.
	personalPoll = 30 * time.Second
	// personalBatch is the number of schedules that one claim takes. A busy minute takes more claims.
	personalBatch = 10
	// personalLease is longer than the time of one digest and its queueing.
	personalLease = 5 * time.Minute
	// maxPersonalAttempts is the number of failed runs after which a run is skipped to the next due time.
	maxPersonalAttempts = 5
	// retryBase is the wait after the first failed run. Each failure doubles it, up to retryMax.
	retryBase = time.Minute
	retryMax  = 30 * time.Minute
)

// PersonalGenerator makes the digest of one person. *Generator implements it.
type PersonalGenerator interface {
	GenerateFor(ctx context.Context, actor, userID string, exclude func(event.Event) bool) (Digest, bool, error)
}

// PersonalPreferences reads the preferences of one person. *preferences.Service implements it.
type PersonalPreferences interface {
	GetFor(ctx context.Context, userID string) (preferences.Preferences, bool, error)
}

// Accounts reads the account of a person. auth.Store implements it.
type Accounts interface {
	UserByID(ctx context.Context, id string) (auth.User, error)
}

// DigestSender hands a stored personal digest to delivery. The address of the person is never
// passed here: delivery reads it when it sends.
type DigestSender interface {
	// Available returns ErrDeliveryOff when the service cannot send personal messages now.
	Available() error
	// Send queues the digest for the channels that reach the person. It returns the channels that it used.
	Send(ctx context.Context, userID, digestID, title, body string, channels []string) ([]string, error)
}

// PersonalRunner makes and sends each person's digest at the time that they chose. It reads the due
// rows of a ScheduleStore, so that only one replica handles each row. It never calls the pipeline,
// and a personal digest never holds a critical event: the generator leaves them out.
type PersonalRunner struct {
	schedules ScheduleStore
	gen       PersonalGenerator
	prefs     PersonalPreferences
	accounts  Accounts
	sender    DigestSender
	never     func(actor string, e event.Event) bool
	now       func() time.Time
	logger    *slog.Logger
}

// NewPersonalRunner builds the runner. The never function tells if a person chose "never notify"
// for an event; it may be nil.
func NewPersonalRunner(schedules ScheduleStore, gen PersonalGenerator, prefs PersonalPreferences, accounts Accounts,
	sender DigestSender, never func(actor string, e event.Event) bool, logger *slog.Logger) *PersonalRunner {
	if logger == nil {
		logger = slog.Default()
	}
	return &PersonalRunner{schedules: schedules, gen: gen, prefs: prefs, accounts: accounts, sender: sender, never: never, now: time.Now, logger: logger}
}

// WithClock replaces the clock; for tests.
func (r *PersonalRunner) WithClock(now func() time.Time) *PersonalRunner {
	r.now = now
	return r
}

// Sync makes the schedule row agree with the preferences of a person. Call it after each save. An
// active schedule gets its next due time; an off schedule loses its row.
func (r *PersonalRunner) Sync(ctx context.Context, userID string, p preferences.Preferences) error {
	next, ok := p.NextDue(r.now())
	if !ok {
		return r.schedules.Delete(ctx, userID)
	}
	return r.schedules.Put(ctx, userID, next)
}

// NextDue returns the next due time of a person and whether they have a schedule.
func (r *PersonalRunner) NextDue(ctx context.Context, userID string) (time.Time, bool, error) {
	e, ok, err := r.schedules.Get(ctx, userID)
	return e.NextDueAt, ok, err
}

// Run handles the due digests until ctx stops.
func (r *PersonalRunner) Run(ctx context.Context) {
	t := time.NewTicker(personalPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := r.Tick(ctx); err != nil && ctx.Err() == nil {
				r.logger.Error("personal digest run failed", "error", err)
			}
		}
	}
}

// Tick claims the due schedules in batches until none is left, and handles each one.
func (r *PersonalRunner) Tick(ctx context.Context) error {
	for ctx.Err() == nil {
		batch, err := r.schedules.Claim(ctx, r.now(), personalLease, personalBatch)
		if err != nil {
			return fmt.Errorf("claim personal digests: %w", err)
		}
		if len(batch) == 0 {
			return nil
		}
		for _, e := range batch {
			if err := r.handle(ctx, e); err != nil {
				r.logger.Error("personal digest failed", "user", e.UserID, "attempts", e.Attempts+1, "error", err)
			}
		}
	}
	return ctx.Err()
}

// handle makes and sends one person's digest, then sets the next due time.
func (r *PersonalRunner) handle(ctx context.Context, e ScheduleEntry) error {
	p, _, err := r.prefs.GetFor(ctx, e.UserID)
	if err != nil {
		return r.fail(ctx, e, p, fmt.Errorf("read preferences: %w", err))
	}
	if !p.Digest.Active() {
		return r.schedules.Delete(ctx, e.UserID)
	}
	u, err := r.accounts.UserByID(ctx, e.UserID)
	if errors.Is(err, auth.ErrNotFound) {
		return r.schedules.Delete(ctx, e.UserID)
	}
	if err != nil {
		return r.fail(ctx, e, p, fmt.Errorf("read account: %w", err))
	}
	// A person who cannot receive messages, or a service that cannot send them, gets no digest now.
	// The held events stay for the next one, so nothing is lost.
	if !u.Active() || r.sender.Available() != nil {
		return r.advance(ctx, e, p, time.Time{})
	}
	exclude := func(evt event.Event) bool {
		return p.Muted(evt) || (r.never != nil && r.never(u.Email, evt))
	}
	d, made, err := r.gen.GenerateFor(ctx, u.Email, e.UserID, exclude)
	if err != nil {
		return r.fail(ctx, e, p, fmt.Errorf("make digest: %w", err))
	}
	var sent time.Time
	if made {
		sent = r.now()
		// The digest is stored before this call, so a failure here leaves it readable in the
		// console. A retry would make an empty digest, so the run ends and the next one is on time.
		queued, err := r.sender.Send(ctx, e.UserID, d.ID, "Your attention digest: "+d.Title, Message(d), p.Digest.Channels)
		if err != nil {
			r.logger.Error("personal digest stored but not queued", "digest", d.ID, "error", err)
		} else if len(queued) == 0 {
			r.logger.Warn("personal digest stored but no channel reaches the person", "digest", d.ID)
		}
	}
	return r.advance(ctx, e, p, sent)
}

// advance ends a run and sets the next due time from the preferences.
func (r *PersonalRunner) advance(ctx context.Context, e ScheduleEntry, p preferences.Preferences, digestAt time.Time) error {
	next, ok := p.NextDue(r.now())
	if !ok {
		return r.schedules.Delete(ctx, e.UserID)
	}
	return r.schedules.Complete(ctx, e.UserID, next, digestAt)
}

// fail ends a failed run. It tries again after a wait that grows, and after the last attempt it
// skips to the next due time, so one broken person never blocks a batch.
func (r *PersonalRunner) fail(ctx context.Context, e ScheduleEntry, p preferences.Preferences, cause error) error {
	// Without usable preferences (the read failed) there is no next due time to compute, so the run
	// waits the longest time and tries again.
	if e.Attempts+1 >= maxPersonalAttempts && p.Digest.Active() {
		if err := r.advance(ctx, e, p, time.Time{}); err != nil {
			return errors.Join(cause, err)
		}
		return cause
	}
	wait := retryBase << e.Attempts
	if wait > retryMax || wait <= 0 {
		wait = retryMax
	}
	if err := r.schedules.Retry(ctx, e.UserID, r.now().Add(wait)); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}
