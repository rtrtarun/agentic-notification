package actions

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
)

const (
	linkTestSecret = "a-link-test-signing-secret-32-bytes-long"
	linkTestBase   = "https://actions.example.test"
)

var linkTestTime = time.Date(2026, 12, 5, 10, 0, 0, 123456789, time.UTC)

func linkEvent(urls map[string]any, labels map[string]any) event.Event {
	payload := map[string]any{"taskId": "T-1", "jobId": "J-1", "actionUrls": urls}
	if labels != nil {
		payload["actionLabels"] = labels
	}
	return event.Event{ID: "n-1", TenantID: "acme", RecipientID: "u1", Payload: payload, CreatedAt: linkTestTime}
}

func newTestLinker(t *testing.T) *Linker {
	t.Helper()
	codec, err := NewCodec(linkTestSecret)
	if err != nil {
		t.Fatal(err)
	}
	l, err := NewLinker(codec, linkTestBase+"/")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestNewLinkerNeedsACodecAndABaseURL(t *testing.T) {
	codec, _ := NewCodec(linkTestSecret)
	if _, err := NewLinker(nil, linkTestBase); err == nil {
		t.Error("no codec accepted")
	}
	if _, err := NewLinker(codec, ""); err == nil {
		t.Error("no base URL accepted")
	}
}

func TestLinksFollowTheTableOrderWithDefaultAndOverriddenLabels(t *testing.T) {
	l := newTestLinker(t)
	// A map has no order; the links come out in the table's.
	evt := linkEvent(map[string]any{"view": "https://t.example/1", "reject": "", "complete": "", "approve": "", "snooze_2h": "", "unblock": ""},
		map[string]any{"complete": "Finish it", "view": "Open task", "reject": "bad\nlabel"})
	links := l.Links(evt)
	keys, labels := []string{}, []string{}
	for _, k := range links {
		keys, labels = append(keys, k.Key), append(labels, k.Label)
	}
	if got := strings.Join(keys, ","); got != "complete,snooze_2h,approve,reject,unblock,view" {
		t.Fatalf("keys = %s", got)
	}
	// "reject" has an invalid override, so the default shows; the others follow the override or the table.
	if got := strings.Join(labels, "|"); got != "Finish it|Snooze 2h|Approve|Reject|Unblock and set In Progress|Open task" {
		t.Fatalf("labels = %s", got)
	}
	for _, k := range links {
		if k.Key == "view" {
			if k.URL != "https://t.example/1" {
				t.Errorf("view URL = %s", k.URL)
			}
			continue
		}
		if !strings.HasPrefix(k.URL, linkTestBase+"/v1/actions/v1.") || strings.Contains(k.URL, "//v1") {
			t.Errorf("%s URL = %s", k.Key, k.URL)
		}
	}
}

func TestLinksAreTheSameEveryTimeAndVerify(t *testing.T) {
	l := newTestLinker(t)
	evt := linkEvent(map[string]any{"complete": "", "snooze_2h": ""}, nil)
	a, b := l.Links(evt), l.Links(evt)
	if len(a) != 2 || a[0].URL != b[0].URL || a[1].URL != b[1].URL || a[0].URL == a[1].URL {
		t.Fatalf("links = %+v / %+v", a, b)
	}
	token := strings.TrimPrefix(a[1].URL, linkTestBase+"/v1/actions/")
	claims, act, err := l.codec.WithClock(func() time.Time { return linkTestTime }).Verify(token)
	if err != nil || act.Key != "snooze_2h" || claims.TenantID != "acme" || claims.UserID != "u1" || claims.NotificationID != "n-1" {
		t.Fatalf("verify = %+v %+v %v", claims, act, err)
	}
	// The same token is made from the stored time with the sub-microsecond part cut, as a store keeps it.
	stored := evt
	stored.CreatedAt = linkTestTime.Truncate(time.Microsecond)
	if got := l.Links(stored); got[1].URL != a[1].URL {
		t.Error("a token made before storing differs from one made after")
	}
}

func TestLinksAreLeftOutWhenTheyCannotBeMade(t *testing.T) {
	l := newTestLinker(t)
	cases := map[string]event.Event{
		"no actionUrls":    {ID: "n-1", TenantID: "acme", RecipientID: "u1", CreatedAt: linkTestTime, Payload: map[string]any{"taskId": "T"}},
		"empty actionUrls": linkEvent(map[string]any{}, nil),
		"no stored time": func() event.Event {
			e := linkEvent(map[string]any{"complete": ""}, nil)
			e.CreatedAt = time.Time{}
			return e
		}(),
		"no task id": func() event.Event {
			e := linkEvent(map[string]any{"complete": ""}, nil)
			delete(e.Payload, "taskId")
			return e
		}(),
		"view is http":       linkEvent(map[string]any{"view": "http://t.example"}, nil),
		"view is not text":   linkEvent(map[string]any{"view": 3.0}, nil),
		"view has a newline": linkEvent(map[string]any{"view": "https://t.example/\nBcc: x"}, nil),
		"unknown key only":   linkEvent(map[string]any{"acknowledge": ""}, nil),
		"bad tenant": func() event.Event {
			e := linkEvent(map[string]any{"complete": ""}, nil)
			e.TenantID = "default"
			return e
		}(),
		"actionUrls wrong type": {ID: "n-1", TenantID: "acme", RecipientID: "u1", CreatedAt: linkTestTime, Payload: map[string]any{"actionUrls": "x"}},
	}
	for name, evt := range cases {
		if got := l.Links(evt); len(got) != 0 {
			t.Errorf("%s: links = %+v", name, got)
		}
		if got := l.Decorate(evt, "body"); got != "body" {
			t.Errorf("%s: body = %q", name, got)
		}
	}
	var none *Linker
	if got := none.Links(linkEvent(map[string]any{"view": "https://t.example"}, nil)); got != nil {
		t.Errorf("a nil Linker made links: %+v", got)
	}
}

func TestDecorateAppendsOneLinePerLink(t *testing.T) {
	l := newTestLinker(t)
	evt := linkEvent(map[string]any{"complete": "", "view": "https://t.example/1"}, nil)
	got := l.Decorate(evt, "Ann assigned you a task.\n")
	lines := strings.Split(got, "\n")
	if lines[0] != "Ann assigned you a task." || lines[1] != "" || lines[2] != "Actions" || len(lines) != 5 {
		t.Fatalf("body = %q", got)
	}
	if !strings.HasPrefix(lines[3], "Mark done: "+linkTestBase+"/v1/actions/") || lines[4] != "View: https://t.example/1" {
		t.Fatalf("lines = %q", lines[3:])
	}
	for _, line := range lines {
		if len(line) > 998 {
			t.Errorf("line of %d characters", len(line))
		}
	}
}

func TestDecorateLeavesOutALinkThatWouldPassTheLineLimit(t *testing.T) {
	l := newTestLinker(t)
	long := "https://t.example/" + strings.Repeat("a", 1000)
	got := l.Decorate(linkEvent(map[string]any{"complete": "", "view": long}, nil), "body")
	if strings.Contains(got, long) || !strings.Contains(got, "Mark done: ") {
		t.Fatalf("body = %q", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if len(line) > 998 {
			t.Errorf("line of %d characters", len(line))
		}
	}
	// With only the long link there is no block at all.
	if got := l.Decorate(linkEvent(map[string]any{"view": long}, nil), "body"); got != "body" {
		t.Fatalf("body = %q", got)
	}
}

type fakeEvents struct {
	evt event.Event
	ok  bool
	err error
	ask [3]string
}

func (f *fakeEvents) GetForRecipient(_ context.Context, tenantID, userID, id string) (event.Event, bool, error) {
	f.ask = [3]string{tenantID, userID, id}
	return f.evt, f.ok, f.err
}

func TestDecoratorReadsTheNotificationOfTheJob(t *testing.T) {
	l := newTestLinker(t)
	ev := &fakeEvents{evt: linkEvent(map[string]any{"complete": ""}, nil), ok: true}
	d := NewDecorator(l, ev)
	job := delivery.Job{EventID: "n-1", TenantID: "acme", RecipientID: "u1", Message: "stored"}
	got, err := d.Decorate(context.Background(), job, "stored")
	if err != nil || !strings.Contains(got, "Mark done: "+linkTestBase+"/v1/actions/") || ev.ask != [3]string{"acme", "u1", "n-1"} {
		t.Fatalf("got %q %v ask %v", got, err, ev.ask)
	}
	if job.Message != "stored" {
		t.Error("the job was changed")
	}

	// A notification that is gone gets the plain body.
	ev.ok = false
	if got, err := d.Decorate(context.Background(), job, "stored"); err != nil || got != "stored" {
		t.Fatalf("missing notification: %q %v", got, err)
	}
	// A failed read is an error the dispatcher retries; it carries no link.
	ev.err = errors.New("db down")
	if _, err := d.Decorate(context.Background(), job, "stored"); err == nil || !errors.Is(err, ev.err) || strings.Contains(err.Error(), "/v1/actions/") {
		t.Fatalf("err = %v", err)
	}
}

func TestActionLinksAreTheLinksAsButtons(t *testing.T) {
	l := newTestLinker(t)
	evt := linkEvent(map[string]any{"complete": "", "view": "https://t.example/1"}, map[string]any{"complete": "Finish it"})
	links, buttons := l.Links(evt), l.ActionLinks(evt)
	if len(buttons) != 2 || len(links) != 2 {
		t.Fatalf("links %d buttons %d", len(links), len(buttons))
	}
	for i := range links {
		if buttons[i].Key != links[i].Key || buttons[i].Label != links[i].Label || buttons[i].URL != links[i].URL {
			t.Fatalf("button %d = %+v, link %+v", i, buttons[i], links[i])
		}
	}
	if got := l.ActionLinks(linkEvent(nil, nil)); len(got) != 0 {
		t.Fatalf("an event without actionUrls got buttons: %+v", got)
	}
	var none *Linker
	if got := none.ActionLinks(evt); len(got) != 0 {
		t.Fatal("a nil linker made buttons")
	}
}

func TestDecoratorActionLinksReadTheNotificationOfTheJob(t *testing.T) {
	l := newTestLinker(t)
	ev := &fakeEvents{evt: linkEvent(map[string]any{"complete": ""}, nil), ok: true}
	d := NewDecorator(l, ev)
	job := delivery.Job{EventID: "n-1", TenantID: "acme", RecipientID: "u1"}
	got, err := d.ActionLinks(context.Background(), job)
	if err != nil || len(got) != 1 || !strings.HasPrefix(got[0].URL, linkTestBase+"/v1/actions/") || ev.ask != [3]string{"acme", "u1", "n-1"} {
		t.Fatalf("got %+v %v ask %v", got, err, ev.ask)
	}
	ev.ok = false
	if got, err := d.ActionLinks(context.Background(), job); err != nil || len(got) != 0 {
		t.Fatalf("missing notification: %+v %v", got, err)
	}
	ev.err = errors.New("db down")
	if _, err := d.ActionLinks(context.Background(), job); err == nil || !errors.Is(err, ev.err) || strings.Contains(err.Error(), "/v1/actions/") {
		t.Fatalf("err = %v", err)
	}
}
