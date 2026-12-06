package actions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/callbacks"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

type svcEnv struct {
	svc    *Service
	codec  *Codec
	events *event.InMemoryRepository
	queue  *failingQueue
	fb     *feedback.MemoryStore
	urls   *callbacks.MemoryStore
	now    time.Time
}

func newSvcEnv(t *testing.T, callbacksOn bool) *svcEnv {
	t.Helper()
	e := &svcEnv{
		events: event.NewInMemoryRepository(), queue: newFailingQueue(), fb: feedback.NewMemoryStore(),
		urls: callbacks.NewMemoryStore(), now: testCreated.Add(time.Hour),
	}
	codec, err := NewCodec(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	e.codec = codec
	e.svc = NewService(codec, NewMemoryStore(e.queue, e.fb), e.events, e.urls, callbacksOn).WithClock(func() time.Time { return e.now })
	if err := e.urls.Put(context.Background(), "tenant_dev", "https://app.example/hook"); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *svcEnv) save(t *testing.T, id, class string, payload map[string]any) {
	t.Helper()
	err := e.events.Save(context.Background(), event.Event{
		ID: id, Source: "taskify", EventType: "task.assigned", Repository: "ws-1", AttentionClass: class,
		TenantID: "tenant_dev", RecipientID: "u-1", CreatedAt: testCreated, Title: "Write <b>the</b> report",
		DecisionState: &event.DecisionState{Status: event.DecisionSent, Reason: "rule"}, Payload: payload,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (e *svcEnv) token(t *testing.T, id, action string) string {
	t.Helper()
	tok, err := e.codec.Mint("tenant_dev", "u-1", id, action, testCreated)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (e *svcEnv) queued(t *testing.T) []delivery.Job {
	t.Helper()
	jobs, err := e.queue.ClaimTenant(context.Background(), e.now.Add(time.Hour), time.Minute, 100)
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func (e *svcEnv) signals(t *testing.T) []feedback.EventFeedback {
	t.Helper()
	rows, err := e.fb.ListTenant(context.Background(), "tenant_dev", feedback.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

var taskPayload = map[string]any{"taskId": "T-42", "jobId": "J-7", "actionUrls": map[string]any{"view": "https://taskify.example/t/42"}}

func TestInspectShowsTheNotificationAndChangesNothing(t *testing.T) {
	e := newSvcEnv(t, true)
	e.save(t, "n-1", event.AttentionStandard, taskPayload)
	tok := e.token(t, "n-1", "complete")

	p, err := e.svc.Inspect(context.Background(), tok)
	if err != nil || p.Label != "Mark done" || p.Title != "Write <b>the</b> report" || p.Done {
		t.Fatalf("Inspect = %+v, %v", p, err)
	}
	if e.queue.total() != 0 || len(e.signals(t)) != 0 {
		t.Fatal("a GET must not queue a callback or record a signal")
	}
	if e.svc.CSRF(tok) == "" || e.svc.Validate(tok) != nil {
		t.Fatal("CSRF or Validate")
	}
}

func TestInspectErrors(t *testing.T) {
	e := newSvcEnv(t, true)
	e.save(t, "n-1", event.AttentionStandard, taskPayload)
	e.save(t, "n-noid", event.AttentionStandard, map[string]any{"jobId": "J-1"})
	e.save(t, "n-longid", event.AttentionStandard, map[string]any{"taskId": strings.Repeat("x", MaxIDLen+1)})
	e.save(t, "n-numid", event.AttentionStandard, map[string]any{"taskId": 7})

	for name, tok := range map[string]string{
		"garbage":              "nope",
		"unknown notification": e.token(t, "n-missing", "complete"),
		"missing task id":      e.token(t, "n-noid", "complete"),
		"id too long":          e.token(t, "n-longid", "complete"),
		"id not a string":      e.token(t, "n-numid", "complete"),
		"missing job id":       e.token(t, "n-longid", "approve"),
	} {
		if _, err := e.svc.Inspect(context.Background(), tok); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", name, err)
		}
	}
	// Another person's notification: the same answer.
	other := event.Event{ID: "n-other", TenantID: "tenant_dev", RecipientID: "u-2", Payload: taskPayload, CreatedAt: testCreated}
	_ = e.events.Save(context.Background(), other)
	if _, err := e.svc.Inspect(context.Background(), e.token(t, "n-other", "complete")); !errors.Is(err, ErrInvalid) {
		t.Errorf("another person's notification: %v", err)
	}
	e.now = testCreated.Add(TokenTTL + time.Minute)
	if _, err := e.svc.Inspect(context.Background(), e.token(t, "n-1", "complete")); !errors.Is(err, ErrExpired) {
		t.Errorf("expired: %v", err)
	}
}

func TestActQueuesOneCallbackAndRecordsOneSignalPerAction(t *testing.T) {
	cases := []struct {
		action, wantAction, wantDuration, wantSignal, wantIDKey, wantID string
	}{
		{"complete", "complete", "", feedback.SignalActed, "taskId", "T-42"},
		{"snooze_2h", "snooze", "2h", feedback.SignalSnoozed, "taskId", "T-42"},
		{"approve", "approve", "", feedback.SignalActed, "jobId", "J-7"},
		{"reject", "reject", "", feedback.SignalActed, "jobId", "J-7"},
		{"unblock", "unblock", "", feedback.SignalActed, "taskId", "T-42"},
	}
	for _, c := range cases {
		t.Run(c.action, func(t *testing.T) {
			e := newSvcEnv(t, true)
			e.save(t, "n-1", event.AttentionStandard, taskPayload)
			tok := e.token(t, "n-1", c.action)

			res, err := e.svc.Act(context.Background(), tok, e.svc.CSRF(tok))
			if err != nil || res.AlreadyDone || res.ViewURL != "https://taskify.example/t/42" {
				t.Fatalf("Act = %+v, %v", res, err)
			}
			jobs := e.queued(t)
			if len(jobs) != 1 {
				t.Fatalf("%d jobs", len(jobs))
			}
			j := jobs[0]
			if j.Channel != delivery.ChannelCallback || j.EventID != CallbackID(tok) || j.TenantID != "tenant_dev" || j.RecipientID != "u-1" || j.Class == event.AttentionCritical {
				t.Fatalf("job = %+v", j)
			}
			var body map[string]string
			if err := json.Unmarshal([]byte(j.Message), &body); err != nil {
				t.Fatal(err)
			}
			if body["callbackId"] != CallbackID(tok) || body["tenantId"] != "tenant_dev" || body["userId"] != "u-1" ||
				body["notificationId"] != "n-1" || body["action"] != c.wantAction || body["duration"] != c.wantDuration ||
				body[c.wantIDKey] != c.wantID || body["occurredAt"] != e.now.UTC().Format(time.RFC3339) {
				t.Fatalf("body = %s", j.Message)
			}
			if _, other := body[map[string]string{"taskId": "jobId", "jobId": "taskId"}[c.wantIDKey]]; other {
				t.Fatalf("the body names the wrong id: %s", j.Message)
			}
			rows := e.signals(t)
			if len(rows) != 1 {
				t.Fatalf("%d signals", len(rows))
			}
			r := rows[0]
			if r.Action != c.wantSignal || r.SnoozeDuration != c.wantDuration || r.EventID != "n-1" || r.UserID != "u-1" ||
				r.Source != "taskify" || r.EventType != "task.assigned" || r.Repository != "ws-1" {
				t.Fatalf("signal = %+v", r)
			}

			// A replay says so and queues nothing.
			again, err := e.svc.Act(context.Background(), tok, e.svc.CSRF(tok))
			if err != nil || !again.AlreadyDone {
				t.Fatalf("replay = %+v, %v", again, err)
			}
			if e.queue.total() != 1 || len(e.signals(t)) != 1 {
				t.Fatal("a replay must not queue or record anything")
			}
			if p, _ := e.svc.Inspect(context.Background(), tok); !p.Done {
				t.Fatal("Inspect must report a used token as done")
			}
		})
	}
}

func TestCallbackBodyHasAFixedKeyOrder(t *testing.T) {
	act, _ := Lookup("snooze_2h")
	body, err := CallbackBody("cb-1", Claims{TenantID: "tenant_dev", UserID: "u-1", NotificationID: "n-1"}, act, "T-42", time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	want := `{"callbackId":"cb-1","tenantId":"tenant_dev","userId":"u-1","notificationId":"n-1","action":"snooze","duration":"2h","taskId":"T-42","occurredAt":"2026-12-05T10:00:00Z"}`
	if err != nil || string(body) != want {
		t.Fatalf("body = %s, %v", body, err)
	}
	act, _ = Lookup("approve")
	body, _ = CallbackBody("cb-2", Claims{TenantID: "t", UserID: "u", NotificationID: "n"}, act, "J-7", time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	if want := `{"callbackId":"cb-2","tenantId":"t","userId":"u","notificationId":"n","action":"approve","jobId":"J-7","occurredAt":"2026-12-05T10:00:00Z"}`; string(body) != want {
		t.Fatalf("body = %s", body)
	}
}

func TestActChecksInOrderAndRefusalsWriteNothing(t *testing.T) {
	e := newSvcEnv(t, true)
	e.save(t, "n-1", event.AttentionStandard, taskPayload)
	tok := e.token(t, "n-1", "complete")
	ctx := context.Background()

	for name, f := range map[string]func() error{
		"forged":       func() error { _, err := e.svc.Act(ctx, "v1.x.y", ""); return err },
		"missing csrf": func() error { _, err := e.svc.Act(ctx, tok, ""); return err },
		"wrong csrf":   func() error { _, err := e.svc.Act(ctx, tok, e.svc.CSRF(e.token(t, "n-1", "approve"))); return err },
		"gone": func() error {
			g := e.token(t, "n-gone", "complete")
			_, err := e.svc.Act(ctx, g, e.svc.CSRF(g))
			return err
		},
	} {
		err := f()
		want := ErrInvalid
		if strings.Contains(name, "csrf") {
			want = ErrForbidden
		}
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
	// Expiry comes before csrf: an expired token with no csrf is expired, not forbidden.
	e.now = testCreated.Add(TokenTTL + time.Hour)
	if _, err := e.svc.Act(ctx, tok, ""); !errors.Is(err, ErrExpired) {
		t.Errorf("expired before csrf: %v", err)
	}
	if e.queue.total() != 0 || len(e.signals(t)) != 0 {
		t.Fatal("a refused click wrote something")
	}
}

func TestActIsNotReadyWithoutCallbacksAndLeavesTheTokenUsable(t *testing.T) {
	for name, setup := range map[string]func(*testing.T) *svcEnv{
		"no callback secret": func(t *testing.T) *svcEnv { return newSvcEnv(t, false) },
		"no callback url": func(t *testing.T) *svcEnv {
			e := newSvcEnv(t, true)
			_ = e.urls.Delete(context.Background(), "tenant_dev")
			return e
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.save(t, "n-1", event.AttentionStandard, taskPayload)
			tok := e.token(t, "n-1", "complete")
			if _, err := e.svc.Act(context.Background(), tok, e.svc.CSRF(tok)); !errors.Is(err, ErrNotReady) {
				t.Fatalf("Act = %v, want ErrNotReady", err)
			}
			if p, _ := e.svc.Inspect(context.Background(), tok); p.Done {
				t.Fatal("a 503 must not use the token")
			}
			// Set up, and the same link works.
			e.svc.callbacksOn = true
			_ = e.urls.Put(context.Background(), "tenant_dev", "https://app.example/hook")
			if res, err := e.svc.Act(context.Background(), tok, e.svc.CSRF(tok)); err != nil || res.AlreadyDone {
				t.Fatalf("Act after setup = %+v, %v", res, err)
			}
		})
	}
}

type brokenURLs struct{}

func (brokenURLs) Get(context.Context, string) (callbacks.Callback, error) {
	return callbacks.Callback{}, errors.New("db down")
}

type brokenEvents struct{}

func (brokenEvents) GetForRecipient(context.Context, string, string, string) (event.Event, bool, error) {
	return event.Event{}, false, errors.New("db down")
}

type brokenStore struct{ Store }

func (brokenStore) Used(context.Context, string, string) (bool, error) {
	return false, errors.New("db down")
}
func (brokenStore) Redeem(context.Context, Use, delivery.Job, feedback.EventFeedback) (bool, error) {
	return false, errors.New("db down")
}

func TestStoreFailuresAreErrorsThatCarryNoTokenAndLeaveTheTokenUsable(t *testing.T) {
	e := newSvcEnv(t, true)
	e.save(t, "n-1", event.AttentionStandard, taskPayload)
	tok := e.token(t, "n-1", "complete")
	csrf := e.svc.CSRF(tok)
	ctx := context.Background()

	cases := map[string]*Service{
		"callback url read": NewService(e.codec, NewMemoryStore(e.queue, e.fb), e.events, brokenURLs{}, true).WithClock(func() time.Time { return e.now }),
		"event read":        NewService(e.codec, NewMemoryStore(e.queue, e.fb), brokenEvents{}, e.urls, true).WithClock(func() time.Time { return e.now }),
		"redeem":            NewService(e.codec, brokenStore{}, e.events, e.urls, true).WithClock(func() time.Time { return e.now }),
	}
	for name, svc := range cases {
		_, err := svc.Act(ctx, tok, csrf)
		if err == nil || errors.Is(err, ErrNotReady) || errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), tok) || strings.Contains(err.Error(), Hash(tok)) || strings.Contains(err.Error(), csrf) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := cases["redeem"].Inspect(ctx, tok); err == nil {
		t.Error("Inspect with a broken store must fail")
	}
	if _, err := cases["event read"].Inspect(ctx, tok); err == nil {
		t.Error("Inspect with a broken event store must fail")
	}
	if e.queue.total() != 0 || len(e.signals(t)) != 0 {
		t.Fatal("a failed click wrote something")
	}
}

func TestViewURLIsOnlyAnHTTPSLink(t *testing.T) {
	for raw, want := range map[string]string{
		"https://taskify.example/t/1": "https://taskify.example/t/1",
		"http://taskify.example/t/1":  "",
		"javascript:alert(1)":         "",
		"//taskify.example":           "",
		"https://":                    "",
		"":                            "",
		"https://x.example/" + strings.Repeat("a", MaxViewURLLen): "",
	} {
		got := viewURL(event.Event{Payload: map[string]any{"actionUrls": map[string]any{"view": raw}}})
		if got != want {
			t.Errorf("viewURL(%.40q) = %q, want %q", raw, got, want)
		}
	}
	if viewURL(event.Event{Payload: map[string]any{"actionUrls": "x"}}) != "" || viewURL(event.Event{}) != "" {
		t.Error("a payload without actionUrls has no view link")
	}
}

func TestTableAndLookup(t *testing.T) {
	keys := []string{"complete", "snooze_2h", "approve", "reject", "unblock", "view"}
	table := Table()
	if len(table) != len(keys) {
		t.Fatalf("%d actions", len(table))
	}
	for i, k := range keys {
		a, ok := Lookup(k)
		if table[i].Key != k || !ok || a.Label == "" || a.Tokenized() != (k != "view") {
			t.Errorf("action %q = %+v", k, a)
		}
	}
	if _, ok := Lookup("acknowledge"); ok {
		t.Error("an unknown key was found")
	}
}

func TestActionTokenForAnotherTenantsEventIsInvalidAndWritesNothing(t *testing.T) {
	ctx := context.Background()
	e := newSvcEnv(t, true)
	e.save(t, "n-1", event.AttentionStandard, taskPayload) // owned by tenant_dev, recipient u-1
	if err := e.urls.Put(ctx, "tenant_other", "https://other.example/hook"); err != nil {
		t.Fatal(err)
	}

	mint := func(tenant, user string) string {
		tok, err := e.codec.Mint(tenant, user, "n-1", "complete", testCreated)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	for name, tok := range map[string]string{
		"another tenant":    mint("tenant_other", "u-1"),
		"another recipient": mint("tenant_dev", "u-2"),
	} {
		if _, err := e.svc.Inspect(ctx, tok); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Inspect = %v, want ErrInvalid", name, err)
		}
		if _, err := e.svc.Act(ctx, tok, e.svc.CSRF(tok)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Act = %v, want ErrInvalid", name, err)
		}
		hash := Hash(tok)
		for _, tenant := range []string{"tenant_dev", "tenant_other"} {
			if used, err := e.svc.store.Used(ctx, tenant, hash); err != nil || used {
				t.Errorf("%s: token marked used for %s (%v, %v)", name, tenant, used, err)
			}
		}
	}
	if e.queue.total() != 0 || len(e.queued(t)) != 0 {
		t.Fatal("a callback job was queued for a token that is not this notification's")
	}
	if len(e.signals(t)) != 0 {
		t.Fatal("feedback was recorded for a token that is not this notification's")
	}
	if rows, err := e.fb.ListTenant(ctx, "tenant_other", feedback.Filter{}); err != nil || len(rows) != 0 {
		t.Fatalf("feedback for the other tenant = %+v, %v", rows, err)
	}

	right := e.token(t, "n-1", "complete")
	if res, err := e.svc.Act(ctx, right, e.svc.CSRF(right)); err != nil || res.AlreadyDone {
		t.Fatalf("the right token after the refusals = %+v, %v", res, err)
	}
	if e.queue.total() != 1 || len(e.signals(t)) != 1 {
		t.Fatalf("the right token queued %d jobs and %d signals, want 1 and 1", e.queue.total(), len(e.signals(t)))
	}
}
