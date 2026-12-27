package delivery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// fakeDirectory is a Recipients whose answers a test can change after a job is queued.
type fakeDirectory struct {
	addr  map[string]string // "tenant|user|channel" -> address
	err   error
	calls []string
}

func (f *fakeDirectory) Address(_ context.Context, tenantID, userID, channel string) (string, error) {
	key := tenantID + "|" + userID + "|" + channel
	f.calls = append(f.calls, key)
	if f.err != nil {
		return "", f.err
	}
	return f.addr[key], nil
}

// tenantSetup wires an outbox and dispatcher with workspace targets for every channel, so a test
// can prove a tenant message never reaches them.
func tenantSetup(p Provider, dir Recipients) (*Dispatcher, *Outbox, *MemoryStore, *clock) {
	store := NewMemoryStore()
	targets := Targets{
		Email: []string{"ops@workspace.example"}, Slack: []string{"https://hooks.slack.com/services/SECRET"},
		SMS: []string{"+14155550100"},
	}
	clk := &clock{t: t0}
	out := NewOutbox(store, targets, map[string][]string{"standard": {ChannelSlack}})
	out.WithClock(clk.now)
	d := NewDispatcher(store, targets, map[string]Provider{ChannelEmail: p, ChannelSlack: p, ChannelSMS: p}, nil).
		WithClock(clk.now).WithRetryPolicy(3, time.Minute)
	if dir != nil {
		d.WithRecipients(dir)
	}
	return d, out, store, clk
}

func tenantMsg(event string, channels ...string) Message {
	return Message{
		EventID: event, Class: "standard", Title: "Assigned", Body: "You have a task", Group: "taskify",
		Channels: channels, TenantID: "acme", RecipientID: "u1",
	}
}

func onlyTenantJob(t *testing.T, s *MemoryStore) Job {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.jobs) != 1 {
		t.Fatalf("want exactly one job, got %d", len(s.jobs))
	}
	for _, j := range s.jobs {
		return *j
	}
	return Job{}
}

func TestDispatcherSendsTenantEmailToTheAddressAtSendTime(t *testing.T) {
	p := &scriptedProvider{}
	dir := &fakeDirectory{addr: map[string]string{"acme|u1|email": "old@person.example"}}
	d, out, store, _ := tenantSetup(p, dir)
	if n, err := out.Enqueue(context.Background(), tenantMsg("n-1", ChannelEmail)); err != nil || n != 1 {
		t.Fatalf("enqueue = %d, %v", n, err)
	}
	// The person changes their address after the job was queued.
	dir.addr["acme|u1|email"] = "new@person.example"
	if n, err := d.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(p.reqs) != 1 {
		t.Fatalf("provider called %d times", len(p.reqs))
	}
	r := p.reqs[0]
	if len(r.EmailRecipients) != 1 || r.EmailRecipients[0] != "new@person.example" {
		t.Fatalf("recipients = %v, want only the address at send time", r.EmailRecipients)
	}
	if len(r.SlackWebhookURLs) > 0 || len(r.SMSRecipients) > 0 || len(r.TeamsWebhookURLs) > 0 {
		t.Fatalf("a tenant request reached workspace channels: %+v", r)
	}
	if r.Title != "Assigned" || r.Message != "You have a task" {
		t.Fatalf("request text = %q / %q", r.Title, r.Message)
	}
	if j := onlyTenantJob(t, store); j.Status != StatusSent {
		t.Fatalf("job = %+v", j)
	}
}

func TestTenantJobNeverStoresTheAddress(t *testing.T) {
	p := &scriptedProvider{errs: []error{errors.New(`550 rejected <new@person.example>`)}}
	dir := &fakeDirectory{addr: map[string]string{"acme|u1|email": "new@person.example"}}
	d, out, store, _ := tenantSetup(p, dir)
	out.Enqueue(context.Background(), tenantMsg("n-1", ChannelEmail))
	d.RunOnce(context.Background())
	j := onlyTenantJob(t, store)
	if strings.Contains(j.LastError, "person.example") || !strings.Contains(j.LastError, "<email>") {
		t.Fatalf("last_error must not carry the address: %q", j.LastError)
	}
	if strings.Contains(j.Message, "person.example") || strings.Contains(j.Title, "person.example") {
		t.Fatalf("the job must not hold the address: %+v", j)
	}
}

func TestTenantJobWithNoEmailContactDiesWithoutRetry(t *testing.T) {
	p := &scriptedProvider{}
	d, out, store, _ := tenantSetup(p, &fakeDirectory{addr: map[string]string{}})
	out.Enqueue(context.Background(), tenantMsg("n-1", ChannelEmail))
	d.RunOnce(context.Background())
	j := onlyTenantJob(t, store)
	if j.Status != StatusDead || j.Attempts != 1 || j.LastError != "permanent delivery failure: recipient has no email contact" {
		t.Fatalf("job = %+v", j)
	}
	if p.calls != 0 {
		t.Fatal("nothing may be sent without an address")
	}
}

func TestTenantLookupErrorRetriesWithBackoff(t *testing.T) {
	p := &scriptedProvider{}
	dir := &fakeDirectory{err: errors.New("database down"), addr: map[string]string{"acme|u1|email": "a@b.example"}}
	d, out, store, clk := tenantSetup(p, dir)
	out.Enqueue(context.Background(), tenantMsg("n-1", ChannelEmail))
	d.RunOnce(context.Background())
	if j := onlyTenantJob(t, store); j.Status != StatusPending || j.Attempts != 1 || !j.NextAttemptAt.Equal(clk.t.Add(time.Minute)) {
		t.Fatalf("a lookup failure must retry with backoff: %+v", j)
	}
	if n, _ := d.RunOnce(context.Background()); n != 0 {
		t.Fatal("retried before the backoff elapsed")
	}
	dir.err = nil
	clk.t = clk.t.Add(time.Minute)
	d.RunOnce(context.Background())
	if j := onlyTenantJob(t, store); j.Status != StatusSent || p.calls != 1 {
		t.Fatalf("after recovery: %+v, %d calls", j, p.calls)
	}
}

func TestTenantJobOnAnotherChannelIsPermanentFailure(t *testing.T) {
	for _, channel := range []string{ChannelSMS, ChannelTeams, "webhook"} {
		t.Run(channel, func(t *testing.T) {
			p := &scriptedProvider{}
			d, out, store, _ := tenantSetup(p, &fakeDirectory{addr: map[string]string{"acme|u1|" + channel: "x"}})
			d.providers[channel] = p
			out.Enqueue(context.Background(), tenantMsg("n-1", channel))
			d.RunOnce(context.Background())
			j := onlyTenantJob(t, store)
			if j.Status != StatusDead || j.Attempts != 1 || !strings.Contains(j.LastError, "email and slack only") {
				t.Fatalf("job = %+v", j)
			}
			if p.calls != 0 {
				t.Fatal("a tenant job must never use workspace targets")
			}
		})
	}
}

func TestTenantJobsAreNeverClaimedWithoutRecipients(t *testing.T) {
	p := &scriptedProvider{}
	d, out, store, _ := tenantSetup(p, nil)
	out.Enqueue(context.Background(), tenantMsg("n-1", ChannelEmail))
	if n, err := d.RunOnce(context.Background()); err != nil || n != 0 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if j := onlyTenantJob(t, store); j.Status != StatusPending || j.Attempts != 0 {
		t.Fatalf("job must stay untouched: %+v", j)
	}
}

func TestDispatcherStillSendsWorkspaceJobsWhenRecipientsAreWired(t *testing.T) {
	p := &scriptedProvider{}
	d, out, store, _ := tenantSetup(p, &fakeDirectory{})
	if n, _ := out.Enqueue(context.Background(), msg("w1", "standard")); n != 1 {
		t.Fatalf("workspace enqueue = %d", n)
	}
	if n, _ := d.RunOnce(context.Background()); n != 1 {
		t.Fatalf("handled %d", n)
	}
	if c, _ := store.Counts(context.Background()); c[StatusSent] != 1 {
		t.Fatalf("counts = %v", c)
	}
	if len(p.reqs[0].SlackWebhookURLs) != 1 {
		t.Fatalf("workspace job must use workspace targets: %+v", p.reqs[0])
	}
}

type failingClaimStore struct {
	*MemoryStore
	err error
}

func (f failingClaimStore) ClaimTenant(context.Context, time.Time, time.Duration, int) ([]Job, error) {
	return nil, f.err
}

func TestRunOnceReportsATenantClaimFailure(t *testing.T) {
	store := failingClaimStore{MemoryStore: NewMemoryStore(), err: errors.New("db")}
	d := NewDispatcher(store, Targets{}, nil, nil).WithRecipients(&fakeDirectory{})
	if _, err := d.RunOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "claim tenant deliveries") {
		t.Fatalf("err = %v", err)
	}
}

func TestOutboxTenantMessageUsesExactlyItsChannelsAndIgnoresWorkspaceRoutes(t *testing.T) {
	_, out, store, _ := tenantSetup(&scriptedProvider{}, nil)
	out.routes["standard"] = []string{ChannelSlack, ChannelSMS}
	// Email is configured for the workspace and the class routes to slack: the tenant message
	// still gets exactly the one channel it names, and a tenant with no channels gets none.
	if n, err := out.Enqueue(context.Background(), tenantMsg("n-1", ChannelEmail)); err != nil || n != 1 {
		t.Fatalf("enqueue = %d, %v", n, err)
	}
	if n, _ := out.Enqueue(context.Background(), tenantMsg("n-2")); n != 0 {
		t.Fatalf("a tenant message without channels queued %d jobs", n)
	}
	// A channel with no workspace target is still queued for a tenant: the address is the person's.
	out.targets = Targets{}
	if n, _ := out.Enqueue(context.Background(), tenantMsg("n-3", ChannelEmail)); n != 1 {
		t.Fatalf("tenant enqueue must not consult workspace targets, queued %d", n)
	}
	list := store.jobs
	for _, j := range list {
		if j.Channel != ChannelEmail || j.TenantID != "acme" || j.RecipientID != "u1" {
			t.Fatalf("job = %+v", j)
		}
	}
}

func TestOutboxTenantNotBeforeDelaysTheJob(t *testing.T) {
	_, out, store, clk := tenantSetup(&scriptedProvider{}, nil)
	later := clk.t.Add(3 * time.Hour)
	m := tenantMsg("n-1", ChannelEmail)
	m.NotBefore = later
	out.Enqueue(context.Background(), m)
	if j := onlyTenantJob(t, store); !j.NextAttemptAt.Equal(later) {
		t.Fatalf("NextAttemptAt = %v, want %v", j.NextAttemptAt, later)
	}
	past := tenantMsg("n-2", ChannelEmail)
	past.NotBefore = clk.t.Add(-time.Hour)
	out.Enqueue(context.Background(), past)
	for _, j := range store.jobs {
		if j.EventID == "n-2" && !j.NextAttemptAt.Equal(clk.t) {
			t.Fatalf("a past NotBefore must mean now, got %v", j.NextAttemptAt)
		}
	}
}

func TestOutboxCriticalTenantMessageIsStillNeverQueued(t *testing.T) {
	_, out, _, _ := tenantSetup(&scriptedProvider{}, nil)
	m := tenantMsg("n-1", ChannelEmail)
	m.Class = "critical"
	if n, _ := out.Enqueue(context.Background(), m); n != 0 {
		t.Fatal("critical events are delivered inline, never queued")
	}
}

func TestRecordDirectWritesTenantAndRecipient(t *testing.T) {
	_, out, store, _ := tenantSetup(&scriptedProvider{}, nil)
	m := tenantMsg("n-1", ChannelEmail)
	m.Class = "critical"
	if err := out.RecordDirect(context.Background(), m, "email", nil); err != nil {
		t.Fatal(err)
	}
	j := onlyTenantJob(t, store)
	if j.TenantID != "acme" || j.RecipientID != "u1" || !j.Direct || j.Status != StatusSent {
		t.Fatalf("direct row = %+v", j)
	}
	if list, _ := store.List(context.Background(), 10); len(list) != 0 {
		t.Fatal("a tenant direct row must not appear in the console list")
	}
	// A workspace direct record still carries no tenant.
	if err := out.RecordDirect(context.Background(), msg("w1", "critical"), "smtp", nil); err != nil {
		t.Fatal(err)
	}
	if list, _ := store.List(context.Background(), 10); len(list) != 1 || list[0].TenantID != "" {
		t.Fatalf("workspace direct row = %+v", list)
	}
}

func TestRedactErrorMasksEmailAddresses(t *testing.T) {
	err := fmt.Errorf(`smtp: 550 5.1.1 <first.last+tag@sub.person.example>: Recipient address rejected; also o'brien@x.io`)
	text := RedactError(err)
	for _, leak := range []string{"person.example", "first.last", "o'brien", "x.io"} {
		if strings.Contains(text, leak) {
			t.Fatalf("redacted text still holds %q: %s", leak, text)
		}
	}
	if strings.Count(text, "<email>") != 2 {
		t.Fatalf("want both addresses masked: %s", text)
	}
	if got := RedactError(errors.New("smtp rcpt: 550 <user@localhost>: unknown")); got != "smtp rcpt: 550 <<email>>: unknown" {
		t.Fatalf("a dotless domain must be masked: %q", got)
	}
	if got := RedactError(errors.New("no at sign here: user@")); got != "no at sign here: user@" {
		t.Fatalf("non-addresses must be left alone: %q", got)
	}
}

func TestJobIsDefaultTenant(t *testing.T) {
	for tenant, want := range map[string]bool{"": true, "default": true, "acme": false} {
		if got := (Job{TenantID: tenant}).IsDefaultTenant(); got != want {
			t.Errorf("Job{%q}.IsDefaultTenant() = %v", tenant, got)
		}
	}
}

// A slow mail server must not hold a long tenant batch: one run takes at most
// tenantBatchSize tenant jobs, and the rest wait for the next run.
func TestRunOnceTakesAtMostTenantBatchSizeTenantJobs(t *testing.T) {
	p := &scriptedProvider{}
	d, out, _, _ := tenantSetup(p, &fakeDirectory{})
	total := tenantBatchSize + 3
	for i := 0; i < total; i++ {
		out.Enqueue(context.Background(), tenantMsg(fmt.Sprintf("n-%d", i), ChannelEmail))
	}
	if n, err := d.RunOnce(context.Background()); err != nil || n != tenantBatchSize {
		t.Fatalf("first run handled %d, %v; want %d", n, err, tenantBatchSize)
	}
	if n, _ := d.RunOnce(context.Background()); n != 3 {
		t.Fatalf("second run handled %d, want 3", n)
	}
}
