package attention

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/auth"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/overrides"
	"github.com/agentpulse/notification-service/pkg/preferences"
)

type sentDigest struct {
	user, id, title, body string
	channels              []string
}

// fakeSender records what the runner hands to delivery.
type fakeSender struct {
	mu        sync.Mutex
	sent      []sentDigest
	off       bool
	sendErr   error
	unreached bool
}

func (f *fakeSender) Available() error {
	if f.off {
		return ErrDeliveryOff
	}
	return nil
}

func (f *fakeSender) Send(_ context.Context, user, id, title, body string, channels []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	f.sent = append(f.sent, sentDigest{user, id, title, body, channels})
	if f.unreached {
		return nil, nil
	}
	return channels, nil
}

func (f *fakeSender) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// runnerRig is a runner over memory stores, with a clock that the test moves.
type runnerRig struct {
	runner   *PersonalRunner
	sched    *MemoryScheduleStore
	digests  *MemoryDigestStore
	prefs    *preferences.Service
	accounts *auth.MemoryStore
	sender   *fakeSender
	now      time.Time
}

func newRig(t *testing.T, events []event.Event) *runnerRig {
	t.Helper()
	g, digests := newGen(events, nil)
	prefs, err := preferences.NewService(ctx, preferences.NewMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	prefs.WithPersonal(preferences.NewMemoryPersonalStore())
	rig := &runnerRig{sched: NewMemoryScheduleStore(), digests: digests, prefs: prefs, accounts: auth.NewMemoryStore(), sender: &fakeSender{}, now: t0.Add(10 * time.Hour)}
	if err := rig.accounts.CreateUser(ctx, auth.User{ID: "alice", Email: "alice@corp.com", Status: auth.StatusActive}); err != nil {
		t.Fatal(err)
	}
	never := func(actor string, e event.Event) bool { return actor == "alice@corp.com" && e.EventType == "issues" }
	rig.runner = NewPersonalRunner(rig.sched, g, prefs, rig.accounts, rig.sender, never, nil).WithClock(func() time.Time { return rig.now })
	return rig
}

func testUser(id string) auth.User {
	return auth.User{ID: id, Email: id + "@corp.com", Status: auth.StatusActive}
}

func dailyAt(at string, channels ...string) preferences.Preferences {
	p := preferences.Default()
	p.Digest = preferences.DigestSchedule{Every: preferences.DigestDaily, At: at, Channels: channels}
	return p
}

// save stores the preferences of a person and syncs the schedule, as the route does.
func (r *runnerRig) save(t *testing.T, user string, p preferences.Preferences) {
	t.Helper()
	saved, err := r.prefs.UpdateFor(ctx, user, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.runner.Sync(ctx, user, saved); err != nil {
		t.Fatal(err)
	}
}

func TestSavingAScheduleCreatesARowAndOffDeletesIt(t *testing.T) {
	rig := newRig(t, nil)
	rig.save(t, "alice", dailyAt("09:00", "email"))
	next, ok, err := rig.runner.NextDue(ctx, "alice")
	if err != nil || !ok || !next.Equal(time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("next due = %v %v %v", next, ok, err)
	}
	off := preferences.Default()
	rig.save(t, "alice", off)
	if _, ok, _ := rig.runner.NextDue(ctx, "alice"); ok {
		t.Fatal("switching the digest off must delete the row")
	}
}

func TestADueDigestIsMadeSentOnTheChosenChannelsAndTheNextOneIsScheduled(t *testing.T) {
	rig := newRig(t, personalEvents())
	rig.save(t, "alice", dailyAt("09:00", "email", "slack"))
	rig.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	if err := rig.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if rig.sender.count() != 1 {
		t.Fatalf("sent = %+v", rig.sender.sent)
	}
	got := rig.sender.sent[0]
	if got.user != "alice" || len(got.channels) != 2 || !strings.Contains(got.title, "digest") {
		t.Fatalf("sent = %+v", got)
	}
	mine, _ := rig.digests.ListFor(ctx, "alice", 5)
	if len(mine) != 1 || mine[0].ID != got.id || mine[0].CreatedBy != "alice@corp.com" {
		t.Fatalf("stored = %+v", mine)
	}
	// "never" for issues removes the over-budget issue; the star stays; critical never appears.
	if mine[0].Count != 2 {
		t.Fatalf("count = %d, want 2 (pull request and star)", mine[0].Count)
	}
	for _, grp := range mine[0].Groups {
		for _, id := range grp.EventIDs {
			if id == "crit" || id == "over" {
				t.Fatalf("%s must not be in the personal digest", id)
			}
		}
	}
	next, ok, _ := rig.runner.NextDue(ctx, "alice")
	if !ok || !next.Equal(time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("next due = %v", next)
	}
	// The same minute again does nothing: the row is not due.
	if err := rig.runner.Tick(ctx); err != nil || rig.sender.count() != 1 {
		t.Fatalf("second tick sent %d (%v)", rig.sender.count(), err)
	}
}

func TestAPersonalMuteIsHonoured(t *testing.T) {
	rig := newRig(t, personalEvents())
	p := dailyAt("09:00", "email")
	p.MutedSources = []string{"github"}
	rig.save(t, "alice", p)
	rig.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	if err := rig.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if rig.sender.count() != 0 {
		t.Fatal("every event is muted, so nothing may be sent")
	}
}

func TestAnEmptyDigestSendsNothingButAdvancesTheSchedule(t *testing.T) {
	rig := newRig(t, nil)
	rig.save(t, "alice", dailyAt("09:00", "email"))
	rig.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	if err := rig.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if rig.sender.count() != 0 {
		t.Fatal("an empty digest must not be sent")
	}
	if list, _ := rig.digests.ListFor(ctx, "alice", 5); len(list) != 0 {
		t.Fatal("an empty digest must not be stored")
	}
	if next, _, _ := rig.runner.NextDue(ctx, "alice"); !next.Equal(time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("the schedule must advance: %v", next)
	}
}

func TestWhenPersonalDeliveryIsOffNoDigestIsMadeAndTheEventsWait(t *testing.T) {
	rig := newRig(t, personalEvents())
	rig.sender.off = true
	rig.save(t, "alice", dailyAt("09:00", "email"))
	rig.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	if err := rig.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if list, _ := rig.digests.ListFor(ctx, "alice", 5); len(list) != 0 || rig.sender.count() != 0 {
		t.Fatal("with delivery off the runner makes and sends nothing")
	}
	rig.sender.off = false
	rig.now = time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)
	if err := rig.runner.Tick(ctx); err != nil || rig.sender.count() != 1 {
		t.Fatalf("the held events must reach the next digest: %d %v", rig.sender.count(), err)
	}
}

func TestAPersonWhoTurnedTheDigestOffOrWasDeletedLosesTheRow(t *testing.T) {
	rig := newRig(t, personalEvents())
	if err := rig.sched.Put(ctx, "alice", t0); err != nil { // the row exists but the preferences are off
		t.Fatal(err)
	}
	if err := rig.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := rig.sched.Get(ctx, "alice"); ok {
		t.Fatal("a row of a person with no active schedule must be deleted")
	}
	rig.save(t, "ghost", dailyAt("09:00", "email"))
	rig.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	if err := rig.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := rig.sched.Get(ctx, "ghost"); ok || rig.sender.count() != 0 {
		t.Fatal("a person with no account gets no digest and no row")
	}
}

func TestAFailedRunIsRetriedLaterAndThenSkipped(t *testing.T) {
	rig := newRig(t, personalEvents())
	rig.save(t, "alice", dailyAt("09:00", "email"))
	rig.runner.gen = failingGenerator{}
	rig.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	for attempt := 1; attempt < maxPersonalAttempts; attempt++ {
		if err := rig.runner.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		e, _, _ := rig.sched.Get(ctx, "alice")
		if e.Attempts != attempt || !e.NextDueAt.After(rig.now) {
			t.Fatalf("attempt %d: %+v", attempt, e)
		}
		rig.now = e.NextDueAt
	}
	if err := rig.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	e, _, _ := rig.sched.Get(ctx, "alice")
	if e.Attempts != 0 || !e.NextDueAt.Equal(time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("after the last attempt the run skips to the next due time: %+v", e)
	}
}

type failingGenerator struct{}

func (failingGenerator) GenerateFor(context.Context, string, string, func(event.Event) bool) (Digest, bool, error) {
	return Digest{}, false, errors.New("store is down")
}

func TestASendFailureKeepsTheDigestAndDoesNotRepeatIt(t *testing.T) {
	rig := newRig(t, personalEvents())
	rig.sender.sendErr = errors.New("queue is down")
	rig.save(t, "alice", dailyAt("09:00", "email"))
	rig.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	if err := rig.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if list, _ := rig.digests.ListFor(ctx, "alice", 5); len(list) != 1 {
		t.Fatal("the digest stays readable in the console")
	}
	if e, _, _ := rig.sched.Get(ctx, "alice"); e.Attempts != 0 || !e.NextDueAt.After(rig.now) {
		t.Fatalf("the schedule still advances: %+v", e)
	}
}

// Two runners on one store: each due person is handled once.
func TestTwoRunnersHandleEachDuePersonOnce(t *testing.T) {
	a := newRig(t, personalEvents())
	b := newRig(t, personalEvents())
	b.runner.schedules, b.sched, b.runner.prefs = a.sched, a.sched, a.prefs
	a.save(t, "alice", dailyAt("09:00", "email"))
	a.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	b.now = a.now
	var wg sync.WaitGroup
	for _, r := range []*PersonalRunner{a.runner, b.runner} {
		wg.Add(1)
		go func(r *PersonalRunner) {
			defer wg.Done()
			_ = r.Tick(ctx)
		}(r)
	}
	wg.Wait()
	if total := a.sender.count() + b.sender.count(); total != 1 {
		t.Fatalf("digests sent = %d, want 1", total)
	}
}

// The runner has no path to the pipeline, and a critical event in the window is not in the digest.
func TestACriticalEventIsNeverInAPersonalDigest(t *testing.T) {
	crit := held("crit", "security_advisory", t0.Add(time.Hour), event.DecisionDigest, nil)
	crit.AttentionClass = event.AttentionCritical
	rig := newRig(t, []event.Event{crit})
	rig.save(t, "alice", dailyAt("09:00", "email"))
	rig.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	if err := rig.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if rig.sender.count() != 0 {
		t.Fatal("a critical event is never held for a digest")
	}
	if list, _ := rig.digests.ListFor(ctx, "alice", 5); len(list) != 0 {
		t.Fatal("no personal digest may hold a critical event")
	}
}

// hostile answers yes to everything. It stands for a "never" choice that matches every event.
func hostile(string, event.Event) bool { return true }

// TestPersonalDigestIgnoresMuteAndNeverForCritical: a person mutes the source and chooses "never"
// for the type. A critical event in the window is still not in the digest, and neither choice
// applies to it in the runner path.
func TestPersonalDigestIgnoresMuteAndNeverForCritical(t *testing.T) {
	crit := held("crit", "security_advisory", t0.Add(time.Hour), event.DecisionDigest, nil)
	crit.AttentionClass = event.AttentionCritical
	keep := held("keep", "star", t0.Add(2*time.Hour), event.DecisionDigest, nil)
	rig := newRig(t, []event.Event{crit, keep})
	rig.runner.never = hostile
	p := dailyAt("09:00", "email")
	p.MutedSources = []string{"github"}
	rig.save(t, "alice", p)

	saved, _, _ := rig.prefs.GetFor(ctx, "alice")
	if saved.Muted(crit) {
		t.Fatal("a mute must not apply to a critical event")
	}
	if !saved.Muted(keep) {
		t.Fatal("the mute must apply to a standard event of the same source")
	}
	ov, err := overrides.NewService(ctx, overrides.NewMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ov.Upsert(ctx, overrides.Override{Source: "github", EventType: "security_advisory", Mode: overrides.ModeNever, CreatedBy: "alice@corp.com"}); err != nil {
		t.Fatal(err)
	}
	if ov.NeverFor("alice@corp.com", crit) {
		t.Fatal("a never choice must not apply to a critical event")
	}

	rig.now = time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
	if err := rig.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	mine, _ := rig.digests.ListFor(ctx, "alice", 5)
	for _, d := range mine {
		for _, grp := range d.Groups {
			for _, id := range grp.EventIDs {
				if id == "crit" {
					t.Fatal("a critical event must not be in a personal digest")
				}
			}
		}
	}
}
