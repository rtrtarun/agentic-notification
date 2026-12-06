package pipeline

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

// fakeLinks is a TenantLinks that appends a marker line, or fails in the way a critical email
// must survive. It records the event it was given.
type fakeLinks struct {
	mu     sync.Mutex
	seen   []event.Event
	panics bool
	empty  bool
}

func (f *fakeLinks) Decorate(evt event.Event, body string) string {
	f.mu.Lock()
	f.seen = append(f.seen, evt)
	f.mu.Unlock()
	if f.panics {
		panic("link maker failed")
	}
	if f.empty {
		return ""
	}
	return body + "\n\nActions\nMark done: https://actions.example.test/v1/actions/TOKEN"
}

func (r *tenantRig) withLinks(l TenantLinks, now func() time.Time) {
	r.p.WithTenants(Tenants{Rules: r.rules, Preferences: r.prefs, Contacts: r.contacts, EmailConfigured: true, Links: l, Now: now})
}

// A critical tenant event is emailed inline with its links, and the time the links were made
// from is the time the event is stored with.
func TestTenantCriticalEmailCarriesLinksAndTheStoredTime(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	links := &fakeLinks{}
	stamp := time.Date(2026, 12, 6, 12, 0, 0, 123456789, time.FixedZone("x", 3600))
	r.withLinks(links, func() time.Time { return stamp })

	crit := criticalTenantEvent("crit-1")
	crit.Body = "Server is down"
	crit.RequestedChannels = []string{"digest"}
	out := r.handle(t, crit)

	if out.AttentionClass != event.AttentionCritical || out.DecisionState.Status != event.DecisionSent {
		t.Fatalf("decision = %s/%s", out.AttentionClass, out.DecisionState.Status)
	}
	if len(r.provider.sent) != 1 || !strings.HasPrefix(r.provider.sent[0].Message, "Server is down\n\nActions\nMark done: ") {
		t.Fatalf("sent = %+v", r.provider.sent)
	}
	want := stamp.UTC().Truncate(time.Microsecond)
	if len(links.seen) != 1 || !links.seen[0].CreatedAt.Equal(want) {
		t.Fatalf("the link maker saw %+v, want time %v", links.seen, want)
	}
	stored, ok, err := r.repo.GetForRecipient(context.Background(), "acme", "u1", "crit-1")
	if err != nil || !ok || !stored.CreatedAt.Equal(want) {
		t.Fatalf("stored = %+v %v %v", stored, ok, err)
	}
	if len(r.tenantJobs(t)) != 0 || len(r.outbox.queued) != 0 {
		t.Fatal("a critical event was queued")
	}
	// The log entry of the inline send holds the app's text, never a link.
	if len(r.outbox.direct) != 1 || strings.Contains(r.outbox.direct[0].Body, "TOKEN") {
		t.Fatalf("direct = %+v", r.outbox.direct)
	}
	if strings.Contains(r.logs.String(), "TOKEN") {
		t.Error("a token reached the logs")
	}
}

// Making links must never stop a critical email: a link maker that panics or returns nothing, or
// no link maker at all, still sends the app's own text inline.
func TestTenantCriticalEmailGoesOutWhenLinksFail(t *testing.T) {
	cases := map[string]TenantLinks{
		"panics":       &fakeLinks{panics: true},
		"empty":        &fakeLinks{empty: true},
		"unconfigured": nil,
	}
	for name, links := range cases {
		t.Run(name, func(t *testing.T) {
			r := newTenantRig(t)
			r.withRules(criticalTenantRule())
			r.p.WithClassifier(r.model).WithAsyncAttention()
			r.budget.refuse = true
			r.withLinks(links, nil)
			crit := criticalTenantEvent("crit-" + name)
			crit.Body = "Server is down"
			out := r.handle(t, crit)
			if out.AttentionClass != event.AttentionCritical || out.DecisionState.Status != event.DecisionSent || out.AttentionPending {
				t.Fatalf("decision = %s/%s pending=%v", out.AttentionClass, out.DecisionState.Status, out.AttentionPending)
			}
			if len(r.provider.sent) != 1 || r.provider.sent[0].Message != "Server is down" || r.provider.sent[0].EmailRecipients[0] != tenantAddr {
				t.Fatalf("sent = %+v", r.provider.sent)
			}
			if r.model.callCount() != 0 || r.budget.callCount() != 0 {
				t.Error("layer 2 or the budget was consulted for a critical event")
			}
		})
	}
}

// A critical event that is only in-app (no address) makes no links and sends nothing.
func TestTenantCriticalInAppOnlyMakesNoLinks(t *testing.T) {
	r := newTenantRig(t)
	r.withRules(criticalTenantRule())
	r.contacts.addr = nil
	links := &fakeLinks{}
	r.withLinks(links, nil)
	out := r.handle(t, criticalTenantEvent("c1"))
	if out.DecisionState.Status != event.DecisionSent || len(links.seen) != 0 || len(r.provider.sent) != 0 {
		t.Fatalf("status %s, links asked %d times, %d sends", out.DecisionState.Status, len(links.seen), len(r.provider.sent))
	}
}

// A queued (non-critical) email never carries links here: the dispatcher adds them at send time.
func TestTenantQueuedMessageHoldsNoLinks(t *testing.T) {
	r := newTenantRig(t)
	links := &fakeLinks{}
	r.withLinks(links, nil)
	r.handle(t, tevt("n-1", "task.assigned"))
	if len(links.seen) != 0 {
		t.Fatal("links were made for a queued message")
	}
	for _, j := range r.tenantJobs(t) {
		if strings.Contains(j.Message, "TOKEN") || strings.Contains(j.Message, "/v1/actions/") {
			t.Fatalf("a queued job holds a link: %+v", j)
		}
	}
}

// Every tenant event is stamped with the time it is stored with, and a given time is kept.
func TestTenantEventsAreStampedWithTheStoredTime(t *testing.T) {
	r := newTenantRig(t)
	stamp := time.Date(2026, 12, 6, 12, 0, 0, 999999999, time.UTC)
	r.withLinks(nil, func() time.Time { return stamp })
	r.handle(t, tevt("n-1", "task.assigned"))
	got, ok, err := r.repo.GetForRecipient(context.Background(), "acme", "u1", "n-1")
	if err != nil || !ok || !got.CreatedAt.Equal(stamp.Truncate(time.Microsecond)) {
		t.Fatalf("stored = %+v %v %v", got, ok, err)
	}
	// Without a clock the real one is used.
	r.withLinks(nil, nil)
	before := time.Now().Add(-time.Second)
	r.handle(t, tevt("n-2", "task.assigned"))
	got, _, _ = r.repo.GetForRecipient(context.Background(), "acme", "u1", "n-2")
	if got.CreatedAt.Before(before) {
		t.Fatalf("created at %v", got.CreatedAt)
	}
}
