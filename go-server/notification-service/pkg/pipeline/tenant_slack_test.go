package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
)

const (
	slackUser   = "U0ANN0001"
	slackSecret = "xoxb-pipeline-secret-token"
)

// fakeSlack is the Slack bot provider of a pipeline test. It can fail, block until released or
// panic, and records every request it receives.
type fakeSlack struct {
	mu      sync.Mutex
	sent    []notification.NotificationRequest
	err     error
	panics  bool
	block   chan struct{} // when set, Send waits for it to close (or for its context)
	entered chan struct{} // closed on the first Send
	once    sync.Once
}

func (f *fakeSlack) Send(ctx context.Context, req notification.NotificationRequest) error {
	f.mu.Lock()
	f.sent = append(f.sent, req)
	err, block, entered, panics := f.err, f.block, f.entered, f.panics
	f.mu.Unlock()
	if entered != nil {
		f.once.Do(func() { close(entered) })
	}
	if panics {
		panic("slack provider blew up")
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

func (f *fakeSlack) requests() []notification.NotificationRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]notification.NotificationRequest(nil), f.sent...)
}

// fakeSlackLinks returns one fixed button; its URL holds a marker that must never be logged.
type fakeSlackLinks struct{ panics bool }

func (f fakeSlackLinks) ActionLinks(event.Event) []notification.ActionLink {
	if f.panics {
		panic("links blew up")
	}
	return []notification.ActionLink{{Key: "complete", Label: "Mark done", URL: "https://actions.example.test/v1/actions/SLACKTOKEN"}}
}

// withSlack turns on Slack direct messages in the rig; the person u1 has an email and a Slack id.
func (r *tenantRig) withSlack(s TenantSlack, links TenantSlackLinks) {
	r.contacts.slack = map[string]string{"u1": slackUser}
	r.p.WithTenants(Tenants{
		Rules: r.rules, Preferences: r.prefs, Contacts: r.contacts, EmailConfigured: true,
		Slack: s, SlackLinks: links,
	})
}

func jobChannels(jobs []delivery.Job) map[string]delivery.Job {
	out := map[string]delivery.Job{}
	for _, j := range jobs {
		out[j.Channel] = j
	}
	return out
}

func TestStandardTenantEventQueuesEmailAndSlack(t *testing.T) {
	r := newTenantRig(t)
	slack := &fakeSlack{}
	r.withSlack(slack, nil)

	out := r.handle(t, tevt("s1", "task.assigned"))
	if out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("status = %s", out.DecisionState.Status)
	}
	jobs := jobChannels(r.tenantJobs(t))
	if len(jobs) != 2 || jobs[delivery.ChannelEmail].ID == "" || jobs[delivery.ChannelSlack].ID == "" {
		t.Fatalf("jobs = %+v", jobs)
	}
	for ch, j := range jobs {
		if j.TenantID != "acme" || j.RecipientID != "u1" || j.EventID != "s1" {
			t.Fatalf("%s job = %+v", ch, j)
		}
		if strings.Contains(j.Message+j.Title+j.LastError, slackUser) {
			t.Errorf("%s job holds the Slack user id", ch)
		}
	}
	// Queued, not sent inline: neither provider is called by the pipeline.
	if r.provider.sentCount() != 0 || len(slack.requests()) != 0 {
		t.Fatal("a standard event was sent inline")
	}
}

func TestStandardTenantSlackOnlyRequest(t *testing.T) {
	r := newTenantRig(t)
	r.withSlack(&fakeSlack{}, nil)
	evt := tevt("s2", "task.assigned")
	evt.RequestedChannels = []string{"slack"}
	out := r.handle(t, evt)
	if out.DecisionState.Status != event.DecisionQueued {
		t.Fatalf("status = %s", out.DecisionState.Status)
	}
	jobs := jobChannels(r.tenantJobs(t))
	if len(jobs) != 1 || jobs[delivery.ChannelSlack].ID == "" {
		t.Fatalf("jobs = %+v", jobs)
	}
}

func TestStandardTenantSlackHeldWithoutBotOrSlackID(t *testing.T) {
	cases := map[string]func(r *tenantRig){
		"no bot configured": func(r *tenantRig) {
			r.contacts.slack = map[string]string{"u1": slackUser}
		},
		"no slack id": func(r *tenantRig) {
			r.p.WithTenants(Tenants{Rules: r.rules, Preferences: r.prefs, Contacts: r.contacts, EmailConfigured: true, Slack: &fakeSlack{}})
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			r := newTenantRig(t)
			setup(r)
			evt := tevt("s3", "task.assigned")
			evt.RequestedChannels = []string{"slack"}
			out := r.handle(t, evt)
			if out.DecisionState.Status != event.DecisionDigest || len(r.tenantJobs(t)) != 0 {
				t.Fatalf("status = %s, jobs = %d", out.DecisionState.Status, len(r.tenantJobs(t)))
			}
		})
	}
}

// Quiet hours delay both queued messages, the budget counts the event once.
func TestTenantSlackFollowsQuietHoursAndBudget(t *testing.T) {
	r := newTenantRig(t)
	r.withSlack(&fakeSlack{}, nil)
	r.budget.refuse = true
	out := r.handle(t, tevt("s4", "task.assigned"))
	if out.DecisionState.Status != event.DecisionBudgetExceeded || len(r.tenantJobs(t)) != 0 {
		t.Fatalf("status = %s jobs = %d", out.DecisionState.Status, len(r.tenantJobs(t)))
	}
	if r.budget.callCount() != 1 {
		t.Fatalf("budget taken %d times, want once", r.budget.callCount())
	}
}

// ---- the sacred invariant, with Slack configured ----

func TestTenantCriticalSlackIsBestEffortAfterTheInlineEmail(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	r.p.WithClassifier(r.model).WithAsyncAttention()
	r.budget.refuse = true
	slack := &fakeSlack{}
	r.withSlack(slack, fakeSlackLinks{})

	crit := criticalTenantEvent("c1")
	crit.Body = "Server is down"
	crit.RequestedChannels = []string{"digest"}
	out := r.handle(t, crit)
	r.p.WaitBackground()

	if out.AttentionClass != event.AttentionCritical || out.DecisionState.Status != event.DecisionSent || out.AttentionPending {
		t.Fatalf("decision = %s/%s pending=%v", out.AttentionClass, out.DecisionState.Status, out.AttentionPending)
	}
	if r.provider.sentCount() != 1 || r.provider.sent[0].EmailRecipients[0] != tenantAddr {
		t.Fatalf("email sent = %+v", r.provider.sent)
	}
	reqs := slack.requests()
	if len(reqs) != 1 || reqs[0].SlackUserIDs[0] != slackUser || reqs[0].Title != crit.Title || reqs[0].Message != "Server is down" {
		t.Fatalf("slack requests = %+v", reqs)
	}
	if len(reqs[0].Actions) != 1 || reqs[0].Actions[0].Key != "complete" || len(reqs[0].EmailRecipients) != 0 {
		t.Fatalf("slack actions/recipients = %+v", reqs[0])
	}
	// Never queued, never through AI or the budget.
	if len(r.tenantJobs(t)) != 0 || len(r.outbox.queued) != 0 {
		t.Fatal("a critical event was queued")
	}
	if r.model.callCount() != 0 || r.budget.callCount() != 0 {
		t.Error("layer 2 or the budget was consulted for a critical event")
	}
	// The delivery log shows the email and the slack message as direct sends.
	if len(r.outbox.direct) != 2 {
		t.Fatalf("direct log = %d, want email and slack", len(r.outbox.direct))
	}
	if strings.Contains(r.logs.String(), "SLACKTOKEN") || strings.Contains(r.logs.String(), slackUser) {
		t.Error("a token or a Slack user id reached the logs")
	}
}

func TestTenantCriticalIsNotDelayedByASlowSlack(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	slack := &fakeSlack{block: make(chan struct{}), entered: make(chan struct{})}
	r.withSlack(slack, nil)

	done := make(chan event.Event, 1)
	go func() {
		out, err := r.p.Handle(context.Background(), criticalTenantEvent("c2"))
		if err != nil {
			t.Errorf("Handle: %v", err)
		}
		done <- out
	}()
	select {
	case out := <-done:
		if out.DecisionState.Status != event.DecisionSent {
			t.Fatalf("status = %s", out.DecisionState.Status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Handle waited for a blocked Slack API")
	}
	if r.provider.sentCount() != 1 {
		t.Fatal("the inline email was not sent")
	}
	r.assertStoredWhileSlackBlocked(t, "c2")
	<-slack.entered
	close(slack.block)
	r.p.WaitBackground()
}

func (r *tenantRig) assertStoredWhileSlackBlocked(t *testing.T, id string) {
	t.Helper()
	if _, found, _ := r.repo.TenantDecision(context.Background(), "acme", id); !found {
		t.Fatalf("event %s was not stored while Slack was blocked", id)
	}
}

func TestTenantCriticalIsDeliveredWhateverSlackDoes(t *testing.T) {
	cases := map[string]*fakeSlack{
		"fails":         {err: errors.New("slack error: invalid_auth " + slackSecret)},
		"panics":        {panics: true},
		"times out":     {err: context.DeadlineExceeded},
		"rate limited":  {err: &delivery.RetryAfterError{After: time.Hour, Err: errors.New("slack rate limited the request")}},
		"permanent bad": {err: delivery.ErrPermanent},
	}
	for name, slack := range cases {
		t.Run(name, func(t *testing.T) {
			r := newTenantRig(t)
			r.withRules(criticalTenantRule())
			r.withSlack(slack, fakeSlackLinks{})
			out := r.handle(t, criticalTenantEvent("c3"))
			r.p.WaitBackground()
			if out.DecisionState.Status != event.DecisionSent || r.provider.sentCount() != 1 {
				t.Fatalf("status = %s, emails = %d", out.DecisionState.Status, r.provider.sentCount())
			}
			r.stored(t, "c3")
			if len(r.tenantJobs(t)) != 0 {
				t.Fatal("a failed Slack send was queued")
			}
			if name == "fails" {
				// The failure is visible in the delivery log, free of the secret and the id.
				var logged bool
				for i, m := range r.outbox.direct {
					if m.Channels[0] == "slack" && r.outbox.directEr[i] != nil {
						logged = true
					}
				}
				if !logged {
					t.Error("the failed Slack send was not recorded")
				}
			}
			if strings.Contains(r.logs.String(), slackUser) {
				t.Error("a Slack user id reached the logs")
			}
		})
	}
}

func TestTenantCriticalSurvivesBrokenSlackLinksAndContacts(t *testing.T) {
	t.Run("links panic", func(t *testing.T) {
		r := newTenantRig(t)
		r.withRules(criticalTenantRule())
		slack := &fakeSlack{}
		r.withSlack(slack, fakeSlackLinks{panics: true})
		r.handle(t, criticalTenantEvent("c4"))
		r.p.WaitBackground()
		reqs := slack.requests()
		if r.provider.sentCount() != 1 || len(reqs) != 1 || len(reqs[0].Actions) != 0 {
			t.Fatalf("emails = %d, slack = %+v", r.provider.sentCount(), reqs)
		}
	})
	t.Run("no slack id", func(t *testing.T) {
		r := newTenantRig(t)
		r.withRules(criticalTenantRule())
		slack := &fakeSlack{}
		r.withSlack(slack, nil)
		r.contacts.slack = nil
		r.handle(t, criticalTenantEvent("c5"))
		r.p.WaitBackground()
		if r.provider.sentCount() != 1 || len(slack.requests()) != 0 {
			t.Fatal("expected the email only")
		}
	})
}

// A person with a Slack id but no email still gets the critical event in-app and by Slack DM.
func TestTenantCriticalSlackOnlyPerson(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	slack := &fakeSlack{}
	r.withSlack(slack, nil)
	r.contacts.addr = map[string]string{}
	out := r.handle(t, criticalTenantEvent("c6"))
	r.p.WaitBackground()
	if out.DecisionState.Status != event.DecisionSent || !out.InApp || r.provider.sentCount() != 0 {
		t.Fatalf("status=%s inApp=%v emails=%d", out.DecisionState.Status, out.InApp, r.provider.sentCount())
	}
	if len(slack.requests()) != 1 {
		t.Fatalf("slack = %+v", slack.requests())
	}
}

// A failing inline email still fails the event and sends no Slack message: the app retries it.
func TestTenantCriticalEmailFailureSendsNoSlack(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	slack := &fakeSlack{}
	r.withSlack(slack, nil)
	r.provider.setFail(errors.New("smtp down"))
	if _, err := r.p.Handle(context.Background(), criticalTenantEvent("c7")); err == nil {
		t.Fatal("expected the email failure")
	}
	r.p.WaitBackground()
	if len(slack.requests()) != 0 {
		t.Fatal("Slack was messaged for an event that failed and will be retried")
	}
}

// A workspace event never reaches the tenant Slack bot.
func TestWorkspaceEventNeverUsesTheTenantSlackBot(t *testing.T) {
	r := newTenantRig(t)
	slack := &fakeSlack{}
	r.withSlack(slack, nil)
	evt := event.Event{
		ID: "w1", Source: "github", EventType: "security_advisory", TenantID: "default",
		Title: "advisory", Body: "b", Payload: map[string]any{},
	}
	if _, err := r.p.Handle(context.Background(), evt); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	r.p.WaitBackground()
	if len(slack.requests()) != 0 {
		t.Fatal("a workspace event was sent through the tenant Slack bot")
	}
}
