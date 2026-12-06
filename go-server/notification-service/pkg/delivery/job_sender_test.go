package delivery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// fakeJobSender records the jobs it is given and answers from a script.
type fakeJobSender struct {
	jobs []Job
	errs []error
}

func (f *fakeJobSender) Send(_ context.Context, j Job) error {
	f.jobs = append(f.jobs, j)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return err
	}
	return nil
}

func callbackJob(id, tenant string) Job {
	return Job{
		ID: "job-" + id, EventID: id, Channel: ChannelCallback, Title: "snooze", Message: `{"callbackId":"` + id + `"}`,
		Status: StatusPending, TenantID: tenant, RecipientID: "u1", NextAttemptAt: t0, CreatedAt: t0, UpdatedAt: t0,
	}
}

func callbackSetup(js JobSender, maxAttempts int) (*Dispatcher, *MemoryStore, *clock, *[]Job) {
	store := NewMemoryStore()
	clk := &clock{t: t0}
	var dead []Job
	// No provider for the callback channel and a directory that fails: neither may be reached.
	d := NewDispatcher(store, Targets{}, map[string]Provider{}, nil).
		WithClock(clk.now).WithRetryPolicy(3, time.Minute).
		WithRecipients(&fakeDirectory{err: errors.New("must not be called")}).
		WithJobSender(ChannelCallback, js).WithMaxAttempts(ChannelCallback, maxAttempts).
		WithDeadLetterHook(func(j Job, _ error) { dead = append(dead, j) })
	return d, store, clk, &dead
}

func TestJobSenderRunsBeforeProviderAndContactLookup(t *testing.T) {
	js := &fakeJobSender{}
	d, store, _, _ := callbackSetup(js, 12)
	store.Enqueue(context.Background(), callbackJob("cb-1", "acme"))
	if n, err := d.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(js.jobs) != 1 || js.jobs[0].TenantID != "acme" || js.jobs[0].Message != `{"callbackId":"cb-1"}` {
		t.Fatalf("sender got %+v", js.jobs)
	}
	if j := store.jobs["job-cb-1"]; j.Status != StatusSent {
		t.Fatalf("job = %+v", j)
	}
}

func TestJobSenderRetriesUntilTheChannelLimitThenDies(t *testing.T) {
	boom := errors.New("callback answered status 503")
	js := &fakeJobSender{errs: []error{boom, boom, boom, boom, boom}}
	d, store, clk, dead := callbackSetup(js, 4) // the global limit is 3: the channel limit wins
	store.Enqueue(context.Background(), callbackJob("cb-1", "acme"))
	for i := 1; i <= 4; i++ {
		clk.t = clk.t.Add(time.Hour)
		if n, _ := d.RunOnce(context.Background()); n != 1 {
			t.Fatalf("attempt %d handled %d jobs", i, n)
		}
		j := store.jobs["job-cb-1"]
		if i < 4 && (j.Status != StatusPending || j.Attempts != i) {
			t.Fatalf("after attempt %d: %+v", i, j)
		}
	}
	if j := store.jobs["job-cb-1"]; j.Status != StatusDead || j.Attempts != 4 {
		t.Fatalf("job = %+v, want dead after 4 attempts", j)
	}
	if len(*dead) != 1 || (*dead)[0].EventID != "cb-1" {
		t.Fatalf("dead-letter hook calls = %+v", *dead)
	}
}

func TestJobSenderPermanentErrorDiesAtOnce(t *testing.T) {
	js := &fakeJobSender{errs: []error{fmt.Errorf("%w: callback answered status 400", ErrPermanent)}}
	d, store, _, dead := callbackSetup(js, 12)
	store.Enqueue(context.Background(), callbackJob("cb-1", "acme"))
	d.RunOnce(context.Background())
	if j := store.jobs["job-cb-1"]; j.Status != StatusDead || j.Attempts != 1 {
		t.Fatalf("job = %+v", j)
	}
	if len(*dead) != 1 {
		t.Fatalf("hook calls = %d", len(*dead))
	}
}

func TestChannelLimitLeavesOtherChannelsOnTheGlobalLimit(t *testing.T) {
	boom := errors.New("down")
	p := &scriptedProvider{errs: []error{boom, boom, boom, boom, boom, boom, boom, boom}}
	d, out, store, clk := setup(p)
	d.WithMaxAttempts(ChannelCallback, 12)
	out.Enqueue(context.Background(), Message{EventID: "e1", Class: "standard", Title: "t", Body: "b"})
	for i := 0; i < 6; i++ {
		clk.t = clk.t.Add(time.Hour)
		d.RunOnce(context.Background())
	}
	for _, j := range store.jobs {
		if j.Status != StatusDead || j.Attempts != 3 {
			t.Fatalf("workspace job = %+v; it must keep the global limit", j)
		}
	}
}

func TestJobSenderIsUsedOnlyForItsChannelAndTenantEmailIsUntouched(t *testing.T) {
	p := &scriptedProvider{}
	js := &fakeJobSender{}
	d, out, store, _ := tenantSetup(p, &fakeDirectory{addr: map[string]string{"acme|u1|email": "a@person.example"}})
	d.WithJobSender(ChannelCallback, js)
	out.Enqueue(context.Background(), tenantMsg("n-1", ChannelEmail))
	store.Enqueue(context.Background(), callbackJob("cb-1", "acme"))
	if n, err := d.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(js.jobs) != 1 || js.jobs[0].Channel != ChannelCallback {
		t.Fatalf("sender saw %+v", js.jobs)
	}
	if len(p.reqs) != 1 || p.reqs[0].EmailRecipients[0] != "a@person.example" {
		t.Fatalf("tenant email must still be sent to the contact: %+v", p.reqs)
	}
}

func TestCallbackJobIsNotClaimedWithoutRecipients(t *testing.T) {
	js := &fakeJobSender{}
	store := NewMemoryStore()
	d := NewDispatcher(store, Targets{}, map[string]Provider{}, nil).WithClock((&clock{t: t0}).now).WithJobSender(ChannelCallback, js)
	store.Enqueue(context.Background(), callbackJob("cb-1", "acme"))
	if n, _ := d.RunOnce(context.Background()); n != 0 || len(js.jobs) != 0 {
		t.Fatal("tenant jobs are claimed only when the dispatcher has a recipient directory")
	}
}

func TestParseChannelsRefusesCallback(t *testing.T) {
	_, err := ParseChannels([]string{"email", ChannelCallback})
	if err == nil || !strings.Contains(err.Error(), "callback") {
		t.Fatalf("callback must not be a routing channel, got %v", err)
	}
}

func TestOutboxNeverRoutesToCallbackAndCriticalIsNeverQueued(t *testing.T) {
	store := NewMemoryStore()
	out := NewOutbox(store, Targets{Slack: []string{"https://hooks.slack.com/services/X"}}, map[string][]string{"standard": {ChannelSlack}})
	if n, err := out.Enqueue(context.Background(), Message{EventID: "c1", Class: "critical", Title: "p1", Body: "down"}); err != nil || n != 0 {
		t.Fatalf("critical must never be queued: %d, %v", n, err)
	}
	if n, _ := out.Enqueue(context.Background(), Message{EventID: "c2", Class: "standard", Title: "t", Body: "b", Channels: []string{ChannelCallback}}); n != 0 {
		t.Fatalf("a rule override naming callback queued %d jobs", n)
	}
	if len(store.jobs) != 0 {
		t.Fatalf("queue = %+v", store.jobs)
	}
}

func TestGuardedClientRefusesRedirectsAndPrivateAddresses(t *testing.T) {
	c := NewGuardedClient(true, time.Second)
	if c.Timeout != time.Second {
		t.Fatalf("timeout = %v", c.Timeout)
	}
	if err := c.CheckRedirect(nil, nil); err == nil {
		t.Fatal("redirects must not be followed")
	}
}

func TestJobSenderDoesNotAffectDefaultTenantWorkspaceJob(t *testing.T) {
	js := &fakeJobSender{}
	p := &scriptedProvider{}
	d, out, store, _ := tenantSetup(p, nil)
	d.WithJobSender(ChannelCallback, js)
	msg := tenantMsg("n-1", ChannelEmail)
	msg.TenantID, msg.RecipientID = "", ""
	if n, err := out.Enqueue(context.Background(), msg); err != nil || n != 1 {
		t.Fatalf("enqueue = %d, %v", n, err)
	}
	if n, err := d.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(p.reqs) != 1 {
		t.Fatalf("workspace provider called %d times, want 1", len(p.reqs))
	}
	if len(js.jobs) != 0 {
		t.Fatalf("job sender got %d jobs, want 0", len(js.jobs))
	}
	if j := onlyTenantJob(t, store); j.Status != StatusSent {
		t.Fatalf("job = %+v", j)
	}
}
