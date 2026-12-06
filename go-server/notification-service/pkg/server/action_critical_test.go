package server

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/callbacks"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

// tripwireCallbacks is a callback store that fails the test when anything reads it and then blocks
// forever: a critical event that waited on callback state would hang.
type tripwireCallbacks struct {
	reads   atomic.Int32
	release chan struct{}
}

func (c *tripwireCallbacks) Put(context.Context, string, string) error { return nil }
func (c *tripwireCallbacks) Get(context.Context, string) (callbacks.Callback, error) {
	c.reads.Add(1)
	<-c.release
	return callbacks.Callback{}, callbacks.ErrNotFound
}
func (c *tripwireCallbacks) Delete(context.Context, string) error { return nil }

// tripwireActions is an action store that is never meant to be called while events are ingested.
type tripwireActions struct {
	calls   atomic.Int32
	release chan struct{}
}

func (a *tripwireActions) Redeem(context.Context, actions.Use, delivery.Job, feedback.EventFeedback) (bool, error) {
	a.calls.Add(1)
	<-a.release
	return false, nil
}
func (a *tripwireActions) Used(context.Context, string, string) (bool, error) {
	a.calls.Add(1)
	<-a.release
	return false, nil
}

func criticalBody(key string) string {
	return notifyBody(key, "task.updated", func(m map[string]any) {
		payloadOf(m)["priority"], payloadOf(m)["jobId"] = "p1_critical", "J-9"
	})
}

// TestCallbackEnqueueNeverRunsForCriticalEvents proves the sacred invariant against the first code
// that enqueues callback jobs: a critical event creates no callback job, and its inline delivery
// does not wait on callback or action-token state (both are wired to stores that block forever and
// are never touched).
func TestCallbackEnqueueNeverRunsForCriticalEvents(t *testing.T) {
	e := newNotifyEnv(t, actionConfig)
	e.setUpTaskify(t)
	cbStore := &tripwireCallbacks{release: make(chan struct{})}
	acStore := &tripwireActions{release: make(chan struct{})}
	t.Cleanup(func() { close(cbStore.release); close(acStore.release) })
	e.s.callbacks = callbacks.NewService(cbStore, callbacks.Policy{AllowedHosts: []string{"127.0.0.1"}, AllowInsecure: true})
	events, _ := e.s.eventRepo.(actions.Events)
	e.s.actions = actions.NewService(e.s.actions.Codec(), acStore, events, e.s.callbacks, true)

	done := make(chan notifyAnswer, 1)
	go func() { done <- e.notify(t, criticalBody("fire"), http.StatusAccepted) }()
	select {
	case got := <-done:
		if got.AttentionClass != "critical" || got.DecisionStatus != "sent" {
			t.Fatalf("critical = %+v", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a critical event waited on callback or action state")
	}
	if msgs := e.mail.sent(); len(msgs) != 1 {
		t.Fatalf("inline mail = %d messages, want 1", len(msgs))
	}
	if cbStore.reads.Load() != 0 || acStore.calls.Load() != 0 {
		t.Fatalf("callback store read %d times, action store called %d times", cbStore.reads.Load(), acStore.calls.Load())
	}
	jobs, err := e.s.deliveryStore.ClaimTenant(context.Background(), time.Now().Add(time.Hour), time.Minute, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if j.Channel == delivery.ChannelCallback {
			t.Fatalf("a critical event created a callback job: %+v", j)
		}
	}
	if e.modelHits.Load() != 0 {
		t.Errorf("the model was called %d times", e.modelHits.Load())
	}
}

// TestActionOnACriticalNotificationQueuesOneCallbackAndChangesNothingElse: "approve" on a critical
// tenant notification queues one callback and records one acted signal; the event's class and
// decision stay as they were, and the next critical event is still delivered inline.
func TestActionOnACriticalNotificationQueuesOneCallbackAndChangesNothingElse(t *testing.T) {
	e := newNotifyEnv(t, actionConfig)
	e.setUpTaskify(t)
	app := newFakeApp(t, 200)
	if _, err := e.s.callbacks.Set(context.Background(), notifyTenant, app.srv.URL+"/hook"); err != nil {
		t.Fatal(err)
	}
	crit := e.notify(t, criticalBody("fire"), http.StatusAccepted)
	if crit.AttentionClass != "critical" || len(e.mail.sent()) != 1 {
		t.Fatalf("critical = %+v, %d mails", crit, len(e.mail.sent()))
	}
	lookup := e.s.eventRepo.(actions.Events)
	before, ok, err := lookup.GetForRecipient(context.Background(), notifyTenant, "u1", crit.ID)
	if err != nil || !ok {
		t.Fatalf("stored event: %v %v", ok, err)
	}
	tok, err := e.s.actions.Codec().Mint(notifyTenant, "u1", crit.ID, "approve", before.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	csrf := e.s.actions.CSRF(tok)

	if rr := call(e.s, http.MethodGet, "/v1/actions/"+tok, "", nil); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Approve") {
		t.Fatalf("GET = %d %s", rr.Code, rr.Body.String())
	}
	rr := call(e.s, http.MethodPost, "/v1/actions/"+tok, "csrf="+csrf, formType)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Done") {
		t.Fatalf("POST = %d %s", rr.Code, rr.Body.String())
	}

	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v: want exactly the one callback", n, err)
	}
	if len(app.bodies) != 1 || !strings.Contains(app.bodies[0], `"action":"approve","jobId":"J-9"`) {
		t.Fatalf("the app received %v", app.bodies)
	}
	rows := tenantFeedbackRows(t, e.s, notifyTenant)
	if len(rows) != 1 || rows[0].Action != feedback.SignalActed || rows[0].EventID != crit.ID {
		t.Fatalf("signals = %+v", rows)
	}
	after, ok, err := lookup.GetForRecipient(context.Background(), notifyTenant, "u1", crit.ID)
	if err != nil || !ok {
		t.Fatalf("stored event after: %v %v", ok, err)
	}
	if after.AttentionClass != event.AttentionCritical || after.DecisionState == nil || before.DecisionState == nil ||
		*after.DecisionState != *before.DecisionState || after.AttentionClass != before.AttentionClass {
		t.Fatalf("the click changed the event: before %+v %+v, after %+v %+v", before.AttentionClass, before.DecisionState, after.AttentionClass, after.DecisionState)
	}

	// The next critical event is still inline, with the callback already queued and sent.
	next := e.notify(t, criticalBody("fire-2"), http.StatusAccepted)
	if next.AttentionClass != "critical" || next.DecisionStatus != "sent" || len(e.mail.sent()) != 2 {
		t.Fatalf("next critical = %+v, %d mails", next, len(e.mail.sent()))
	}
	if e.modelHits.Load() != 0 {
		t.Errorf("the model was called %d times", e.modelHits.Load())
	}
}
