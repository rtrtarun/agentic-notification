package appnotify

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

// fakePipeline records the events it is given.
type fakePipeline struct {
	mu      sync.Mutex
	events  []event.Event
	seen    map[string]bool
	err     error
	gate    chan struct{} // when set, Handle waits on it
	entered chan struct{} // when set, Handle sends on it as it starts (buffer it)
	active  int32
	peak    int32
	out     func(event.Event) event.Event
}

func (f *fakePipeline) Handle(ctx context.Context, evt event.Event) (event.Event, error) {
	// Count this call as active before announcing it: a test that has seen N entered signals
	// reads active and must find all N counted.
	n := atomic.AddInt32(&f.active, 1)
	defer atomic.AddInt32(&f.active, -1)
	if f.entered != nil {
		f.entered <- struct{}{}
	}
	for {
		p := atomic.LoadInt32(&f.peak)
		if n <= p || atomic.CompareAndSwapInt32(&f.peak, p, n) {
			break
		}
	}
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return evt, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return evt, f.err
	}
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	if f.seen[evt.ID] {
		return evt, pipeline.ErrDuplicateDelivery
	}
	f.seen[evt.ID] = true
	f.events = append(f.events, evt)
	if f.out != nil {
		return f.out(evt), nil
	}
	evt.AttentionClass = event.AttentionStandard
	evt.DecisionState = &event.DecisionState{Status: event.DecisionQueued}
	return evt, nil
}

type fakeDecisions struct {
	d     event.TenantDecision
	found bool
	err   error
	asked [2]string
}

func (f *fakeDecisions) TenantDecision(_ context.Context, tenantID, id string) (event.TenantDecision, bool, error) {
	f.asked = [2]string{tenantID, id}
	return f.d, f.found, f.err
}

// taskifyRequest is the body shape Taskify's domain.Notification sends: priorityHint always
// present (even empty), channels left out unless set, payload with its reserved keys.
func taskifyRequest() Request {
	return Request{
		IdempotencyKey: "task.assigned:7c9e6679:u-42:3", TenantID: "acme", UserID: "u-42", Source: "taskify",
		EventType: "task.assigned", Title: "You were assigned: Ship the release", Body: "Ann assigned you a task.\nDue Friday.",
		PriorityHint: "",
		Payload: map[string]any{
			"taskId": "7c9e6679", "workspaceId": "w1", "status": "todo", "priority": "p2_high", "labels": []any{"release"},
			"actorId": "a1", "actorKind": "human", "version": float64(3),
			"actionUrls": map[string]any{"complete": "https://taskify.example/api/tasks/7c9e6679/complete", "view": "https://taskify.example/t/7c9e6679"},
		},
	}
}

func TestSubmitAcceptsTaskifyBodies(t *testing.T) {
	bodies := map[string]func(*Request){
		"as sent":       func(*Request) {},
		"no source":     func(r *Request) { r.Source = "" },
		"critical hint": func(r *Request) { r.PriorityHint = "critical" },
		"bypass digest": func(r *Request) {
			r.Channels = []string{"slack", "email", "in_app"}
			r.Payload["bypassDigest"] = true
		},
		"deferred": func(r *Request) {
			r.Channels = []string{"digest"}
			r.Payload["digestSummary"] = "Ship the release"
		},
		"mention":      func(r *Request) { r.EventType = "task.comment_added"; r.Payload["isMentioned"] = true },
		"null payload": func(r *Request) { r.Payload = nil },
		"agent event":  func(r *Request) { r.EventType = "agent.approval_requested"; r.PriorityHint = "high" },
		"long key":     func(r *Request) { r.IdempotencyKey = strings.Repeat("k", 320) },
	}
	for name, mutate := range bodies {
		t.Run(name, func(t *testing.T) {
			fp := &fakePipeline{}
			req := taskifyRequest()
			mutate(&req)
			res, err := NewService(fp, nil).Submit(context.Background(), req)
			if err != nil {
				t.Fatalf("Submit: %v", err)
			}
			if res.Duplicate || !strings.HasPrefix(res.ID, "n-") || res.AttentionClass != event.AttentionStandard || res.DecisionStatus != event.DecisionQueued {
				t.Fatalf("result = %+v", res)
			}
		})
	}
}

func TestSubmitBuildsTheEvent(t *testing.T) {
	fp := &fakePipeline{}
	req := taskifyRequest()
	req.PriorityHint = "high"
	req.Channels = []string{"email", "in_app"}
	res, err := NewService(fp, nil).Submit(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	evt := fp.events[0]
	if evt.ID != tenant.EventID("acme", req.IdempotencyKey) || evt.ID != res.ID {
		t.Errorf("id = %s", evt.ID)
	}
	if evt.TenantID != "acme" || evt.RecipientID != "u-42" || evt.IdempotencyKey != req.IdempotencyKey ||
		evt.Source != "taskify" || evt.EventType != "task.assigned" || evt.Title != req.Title || evt.Body != req.Body {
		t.Errorf("event = %+v", evt)
	}
	if evt.AttentionClass != "" || evt.DecisionState != nil {
		t.Error("the service must not decide anything: the pipeline does")
	}
	if got := evt.Payload["priorityHint"]; got != "high" {
		t.Errorf("priorityHint = %v", got)
	}
	if _, mutated := req.Payload["priorityHint"]; mutated {
		t.Error("the caller's payload was changed")
	}
	if strings.Join(evt.RequestedChannels, ",") != "email,in_app" {
		t.Errorf("channels = %v", evt.RequestedChannels)
	}
	// An empty hint adds nothing to the payload.
	req2 := taskifyRequest()
	req2.IdempotencyKey = "other"
	NewService(fp, nil).Submit(context.Background(), req2)
	if _, has := fp.events[1].Payload["priorityHint"]; has {
		t.Error("an empty priorityHint must not be copied")
	}
	if len(fp.events[1].RequestedChannels) != 0 {
		t.Errorf("channels = %v", fp.events[1].RequestedChannels)
	}
}

func TestSubmitDefaultsTheSource(t *testing.T) {
	fp := &fakePipeline{}
	req := taskifyRequest()
	req.Source = ""
	if _, err := NewService(fp, nil).Submit(context.Background(), req); err != nil || fp.events[0].Source != DefaultSource {
		t.Fatalf("err = %v source = %q", err, fp.events[0].Source)
	}
}

func TestSubmitPassesThroughTheDecision(t *testing.T) {
	fp := &fakePipeline{out: func(e event.Event) event.Event {
		e.AttentionClass, e.DecisionState = event.AttentionCritical, &event.DecisionState{Status: event.DecisionSent}
		return e
	}}
	res, err := NewService(fp, nil).Submit(context.Background(), taskifyRequest())
	if err != nil || res.AttentionClass != event.AttentionCritical || res.DecisionStatus != event.DecisionSent {
		t.Fatalf("res = %+v err = %v", res, err)
	}
	fp.out = func(e event.Event) event.Event { e.AttentionClass = event.AttentionStandard; return e }
	req := taskifyRequest()
	req.IdempotencyKey = "no-state"
	if res, _ = NewService(fp, nil).Submit(context.Background(), req); res.DecisionStatus != "" {
		t.Fatalf("status = %q", res.DecisionStatus)
	}
}

func TestSubmitRepeatIsADuplicateWithTheStoredDecision(t *testing.T) {
	fp := &fakePipeline{}
	dec := &fakeDecisions{d: event.TenantDecision{AttentionClass: event.AttentionCritical, Status: event.DecisionSent}, found: true}
	svc := NewService(fp, dec)
	first, err := svc.Submit(context.Background(), taskifyRequest())
	if err != nil || first.Duplicate {
		t.Fatalf("first = %+v %v", first, err)
	}
	// A repeat with a different body is still a duplicate: the first request wins.
	again := taskifyRequest()
	again.Title, again.Body = "Something else", "Entirely different"
	res, err := svc.Submit(context.Background(), again)
	if err != nil || !res.Duplicate || res.ID != first.ID {
		t.Fatalf("repeat = %+v %v", res, err)
	}
	if res.AttentionClass != event.AttentionCritical || res.DecisionStatus != event.DecisionSent {
		t.Errorf("a duplicate must carry the stored values: %+v", res)
	}
	if dec.asked != [2]string{"acme", first.ID} {
		t.Errorf("asked = %v", dec.asked)
	}
	if len(fp.events) != 1 {
		t.Errorf("%d events reached the pipeline", len(fp.events))
	}
}

func TestSubmitDuplicateEdgeCases(t *testing.T) {
	fp := &fakePipeline{err: pipeline.ErrDuplicateDelivery}
	if res, err := NewService(fp, nil).Submit(context.Background(), taskifyRequest()); err != nil || !res.Duplicate {
		t.Fatalf("no reader: %+v %v", res, err)
	}
	if _, err := NewService(fp, &fakeDecisions{}).Submit(context.Background(), taskifyRequest()); !errors.Is(err, ErrNotVisibleYet) {
		t.Fatalf("not found: %v", err)
	}
	boom := errors.New("db down")
	if _, err := NewService(fp, &fakeDecisions{err: boom}).Submit(context.Background(), taskifyRequest()); !errors.Is(err, boom) || IsInvalid(err) {
		t.Fatalf("lookup error: %v", err)
	}
}

func TestSubmitPipelineFailureIsNotAValidationError(t *testing.T) {
	boom := errors.New("deliver critical event: smtp down")
	_, err := NewService(&fakePipeline{err: boom}, nil).Submit(context.Background(), taskifyRequest())
	if !errors.Is(err, boom) || IsInvalid(err) {
		t.Fatalf("err = %v", err)
	}
}

// waitForRefs blocks until n holders and waiters are registered for the request's key. It yields
// instead of sleeping, so it ends as soon as the state is reached.
func waitForRefs(t *testing.T, svc *Service, req Request, n int) {
	t.Helper()
	evt, err := buildEvent(req)
	if err != nil {
		t.Fatal(err)
	}
	for {
		svc.locks.mu.Lock()
		e := svc.locks.entries[evt.ID]
		got := 0
		if e != nil {
			got = e.refs
		}
		svc.locks.mu.Unlock()
		if got >= n {
			return
		}
		runtime.Gosched()
	}
}

func TestSubmitSerialisesTheSameKeyAndRunsDifferentKeysTogether(t *testing.T) {
	gate := make(chan struct{})
	fp := &fakePipeline{gate: gate, entered: make(chan struct{}, 8)}
	svc := NewService(fp, &fakeDecisions{found: true})
	var wg sync.WaitGroup
	results := make([]Result, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := svc.Submit(context.Background(), taskifyRequest())
			if err != nil {
				t.Errorf("Submit: %v", err)
			}
			results[i] = res
		}(i)
	}
	<-fp.entered                             // one request is inside Handle
	waitForRefs(t, svc, taskifyRequest(), 3) // and the other two are waiting for the key
	if n := atomic.LoadInt32(&fp.active); n != 1 {
		t.Fatalf("%d concurrent Handle calls for one key", n)
	}
	close(gate)
	wg.Wait()
	dups := 0
	for _, r := range results {
		if r.Duplicate {
			dups++
		}
	}
	if dups != 2 || len(fp.events) != 1 {
		t.Fatalf("duplicates = %d, events = %d", dups, len(fp.events))
	}

	// Different keys do not wait for each other.
	fp2 := &fakePipeline{gate: make(chan struct{}), entered: make(chan struct{}, 8)}
	svc2 := NewService(fp2, nil)
	for _, key := range []string{"a", "b"} {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			req := taskifyRequest()
			req.IdempotencyKey = key
			svc2.Submit(context.Background(), req)
		}(key)
	}
	<-fp2.entered
	<-fp2.entered // both are inside Handle while neither has finished
	if n := atomic.LoadInt32(&fp2.active); n != 2 {
		t.Fatalf("different keys ran %d at a time, want 2", n)
	}
	close(fp2.gate)
	wg.Wait()
}

func TestSubmitWaiterGivesUpWhenItsContextEnds(t *testing.T) {
	gate := make(chan struct{})
	fp := &fakePipeline{gate: gate, entered: make(chan struct{}, 8)}
	svc := NewService(fp, nil)
	done := make(chan struct{})
	go func() {
		svc.Submit(context.Background(), taskifyRequest())
		close(done)
	}()
	<-fp.entered
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() {
		_, err := svc.Submit(ctx, taskifyRequest())
		errc <- err
	}()
	waitForRefs(t, svc, taskifyRequest(), 2)
	cancel()
	err := <-errc
	if !errors.Is(err, context.Canceled) || IsInvalid(err) {
		t.Fatalf("err = %v", err)
	}
	close(gate)
	<-done
	if len(svc.locks.entries) != 0 {
		t.Errorf("lock entries leaked: %d", len(svc.locks.entries))
	}
}

// failFirstPipeline fails its first Handle call after the test releases it, then accepts.
type failFirstPipeline struct {
	entered chan struct{}
	release chan struct{}
	calls   int32
}

func (f *failFirstPipeline) Handle(_ context.Context, evt event.Event) (event.Event, error) {
	if atomic.AddInt32(&f.calls, 1) == 1 {
		f.entered <- struct{}{}
		<-f.release
		return evt, errors.New("deliver critical event: smtp down")
	}
	evt.AttentionClass = event.AttentionStandard
	evt.DecisionState = &event.DecisionState{Status: event.DecisionQueued}
	return evt, nil
}

// TestSubmitWaiterRunsHandleItselfWhenFirstAttemptFails: a request that failed stored nothing, so
// the waiting repeat is not a duplicate; it runs the pipeline itself.
func TestSubmitWaiterRunsHandleItselfWhenFirstAttemptFails(t *testing.T) {
	fp := &failFirstPipeline{entered: make(chan struct{}, 1), release: make(chan struct{})}
	svc := NewService(fp, &fakeDecisions{})
	type answer struct {
		res Result
		err error
	}
	first, second := make(chan answer, 1), make(chan answer, 1)
	go func() {
		res, err := svc.Submit(context.Background(), taskifyRequest())
		first <- answer{res, err}
	}()
	<-fp.entered
	go func() {
		res, err := svc.Submit(context.Background(), taskifyRequest())
		second <- answer{res, err}
	}()
	waitForRefs(t, svc, taskifyRequest(), 2)
	close(fp.release)

	if a := <-first; a.err == nil {
		t.Fatalf("the first attempt must fail: %+v", a)
	}
	a := <-second
	if a.err != nil || a.res.Duplicate || a.res.DecisionStatus != event.DecisionQueued {
		t.Fatalf("second = %+v err = %v; it must run Handle itself and not be a duplicate", a.res, a.err)
	}
	if n := atomic.LoadInt32(&fp.calls); n != 2 {
		t.Fatalf("Handle ran %d times, want 2", n)
	}
	if len(svc.locks.entries) != 0 {
		t.Errorf("lock entries leaked: %d", len(svc.locks.entries))
	}
}
