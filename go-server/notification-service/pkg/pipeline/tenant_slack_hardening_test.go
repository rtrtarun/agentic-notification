package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/preferences"
)

// A failed Save makes the app retry. The critical Slack message waits for a stored event, so the
// retry sends one message, not two, and none for an event that was never stored.
func TestTenantCriticalSlackNotSentWhenSaveFails(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	slack := &fakeSlack{}
	r.withSlack(slack, fakeSlackLinks{})

	r.p.eventRepo = failingSaveRepo{r.repo}
	if _, err := r.p.Handle(context.Background(), criticalTenantEvent("c8")); err == nil {
		t.Fatal("expected the save error")
	}
	r.p.WaitBackground()
	if n := len(slack.requests()); n != 0 {
		t.Fatalf("Slack was messaged %d times for an event that was never stored", n)
	}
	if r.provider.sentCount() != 1 {
		t.Fatalf("the inline email path must be unchanged: sent %d", r.provider.sentCount())
	}
	r.notStored(t, "c8")

	r.p.eventRepo = r.repo
	out := r.handle(t, criticalTenantEvent("c8"))
	r.p.WaitBackground()
	if out.DecisionState.Status != event.DecisionSent || r.provider.sentCount() != 2 {
		t.Fatalf("retry = %s, emails = %d (at-least-once)", out.DecisionState.Status, r.provider.sentCount())
	}
	if n := len(slack.requests()); n != 1 {
		t.Fatalf("the retry sent %d Slack messages, want 1", n)
	}
	r.stored(t, "c8")
}

// ctxCheckOutbox refuses RecordDirect with a finished context, as a database would.
type ctxCheckOutbox struct{ *spyOutbox }

func (o ctxCheckOutbox) RecordDirect(ctx context.Context, m delivery.Message, ch string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return o.spyOutbox.RecordDirect(ctx, m, ch, err)
}

// Slack that uses its whole timeout must still leave the dead direct row.
func TestCriticalSlackRecordSurvivesSlowSlack(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	slack := &fakeSlack{block: make(chan struct{})} // never released: Send ends with the timeout
	r.withSlack(slack, nil)
	r.p.slackTimeout = 50 * time.Millisecond
	r.p.outbox = ctxCheckOutbox{r.outbox}

	r.handle(t, criticalTenantEvent("c9"))
	r.p.WaitBackground()

	var recorded bool
	r.outbox.mu.Lock()
	for i, m := range r.outbox.direct {
		if m.Channels[0] == "slack" && r.outbox.directEr[i] != nil {
			recorded = true
		}
	}
	r.outbox.mu.Unlock()
	if !recorded {
		t.Fatal("the failed Slack send left no record after it used its whole timeout")
	}
}

// With Slack hanging, a burst of critical events starts at most maxCriticalSlackSends sends and
// every email still goes out inline.
func TestCriticalSlackBurstIsCappedAndEmailsStillGoOut(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	slack := &fakeSlack{block: make(chan struct{})}
	r.withSlack(slack, nil)

	const burst = maxCriticalSlackSends + 8
	for i := 0; i < burst; i++ {
		r.handle(t, criticalTenantEvent("burst-"+string(rune('a'+i))))
	}
	if r.provider.sentCount() != burst {
		t.Fatalf("emails = %d, want %d", r.provider.sentCount(), burst)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(slack.requests()) < maxCriticalSlackSends && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := len(slack.requests()); n != maxCriticalSlackSends {
		t.Fatalf("slack sends in flight = %d, want exactly the cap %d", n, maxCriticalSlackSends)
	}
	if got := r.p.WaitBackgroundFor(20 * time.Millisecond); got != maxCriticalSlackSends {
		t.Fatalf("WaitBackgroundFor on a hung Slack = %d, want %d unfinished", got, maxCriticalSlackSends)
	}
	close(slack.block)
	if got := r.p.WaitBackgroundFor(3 * time.Second); got != 0 {
		t.Fatalf("unfinished after release = %d", got)
	}
	if n := len(slack.requests()); n != maxCriticalSlackSends {
		t.Fatalf("slack sends = %d after the burst, want %d", n, maxCriticalSlackSends)
	}
	// Room again once the sends finished.
	r.handle(t, criticalTenantEvent("after"))
	r.p.WaitBackground()
	if n := len(slack.requests()); n != maxCriticalSlackSends+1 {
		t.Fatalf("slack sends = %d, want one more after the burst drained", n)
	}
}

// One decision, two channels: quiet hours delay both jobs to the window's end together, and the
// budget is not touched for a delayed event (as for email alone).
func TestTenantStandardDelayedQueuesBothChannelsAtTheWindowEnd(t *testing.T) {
	r := newTenantRig(t)
	r.withSlack(&fakeSlack{}, nil)
	until := tenantNow.Add(3 * time.Hour)
	r.prefs.adj = preferences.Adjustment{AttentionClass: event.AttentionStandard, Status: event.DecisionDelayed, Reason: "quiet hours", Until: until}
	r.prefs.ok = true

	out := r.handle(t, tevt("q1", "task.assigned"))
	if out.DecisionState.Status != event.DecisionDelayed {
		t.Fatalf("status = %s", out.DecisionState.Status)
	}
	jobs := jobChannels(r.tenantJobs(t))
	if len(jobs) != 2 || jobs[delivery.ChannelEmail].ID == "" || jobs[delivery.ChannelSlack].ID == "" {
		t.Fatalf("jobs = %+v", jobs)
	}
	for ch, j := range jobs {
		if !j.NextAttemptAt.Equal(until) {
			t.Errorf("%s job due %v, want the window end %v", ch, j.NextAttemptAt, until)
		}
	}
	if n := r.budget.callCount(); n != 0 {
		t.Errorf("budget takes = %d; a delayed event takes none (neither at ingest nor at release)", n)
	}
}

// Two jobs, one interruption: the budget is charged once.
func TestTenantStandardAllowedTakesBudgetOnceForTwoJobs(t *testing.T) {
	r := newTenantRig(t)
	r.withSlack(&fakeSlack{}, nil)
	out := r.handle(t, tevt("b1", "task.assigned"))
	if out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("status = %s", out.DecisionState.Status)
	}
	if jobs := r.tenantJobs(t); len(jobs) != 2 {
		t.Fatalf("jobs = %+v", jobs)
	}
	if n := r.budget.callCount(); n != 1 {
		t.Fatalf("budget takes = %d, want exactly 1 for two jobs", n)
	}
}
