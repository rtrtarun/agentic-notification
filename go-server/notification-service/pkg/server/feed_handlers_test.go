package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/event"
)

const feedPath = "/v1/tenants/tenant_dev/users/u1/in-app-feed"

type feedItem struct {
	ID             string         `json:"id"`
	EventType      string         `json:"eventType"`
	Title          string         `json:"title"`
	Payload        map[string]any `json:"payload"`
	AttentionClass string         `json:"attentionClass"`
	DecisionStatus string         `json:"decisionStatus"`
	Actions        []struct {
		Key, Label, URL string
	} `json:"actions"`
}

type feedAnswer struct {
	Items      []feedItem `json:"items"`
	NextCursor string     `json:"nextCursor"`
}

func (e *notifyEnv) feed(t *testing.T, path string, want int) feedAnswer {
	t.Helper()
	rr := e.do(http.MethodGet, path, "")
	if rr.Code != want {
		t.Fatalf("GET %s = %d %s, want %d", path, rr.Code, rr.Body.String(), want)
	}
	var out feedAnswer
	if want == http.StatusOK {
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", rr.Body.String(), err)
		}
	}
	return out
}

func TestInAppFeedStatuses(t *testing.T) {
	s := newAuthServer(t, nil)
	if rr := call(s, http.MethodGet, feedPath, "", nil); rr.Code != http.StatusUnauthorized {
		t.Errorf("no key = %d", rr.Code)
	}
	admin := signIn(t, s, adminEmail, adminPass)
	if rr := call(s, http.MethodGet, feedPath, "", admin.apply(false)); rr.Code != http.StatusUnauthorized {
		t.Errorf("a session = %d, want 401", rr.Code)
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if rr := call(s, m, feedPath, "", withBearer); rr.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 405", m, rr.Code)
		}
	}
	rr := call(s, http.MethodGet, feedPath, "", withBearer)
	if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != `{"items":[]}` {
		t.Errorf("empty feed = %d %s", rr.Code, rr.Body.String())
	}
	bad := map[string]string{
		"default":          "/v1/tenants/default/users/u1/in-app-feed",
		"DEFAULT":          "/v1/tenants/DEFAULT/users/u1/in-app-feed",
		"Default":          "/v1/tenants/Default/users/u1/in-app-feed",
		"bad tenant":       "/v1/tenants/-x/users/u1/in-app-feed",
		"bad user":         "/v1/tenants/tenant_dev/users/-u/in-app-feed",
		"limit 0":          feedPath + "?limit=0",
		"limit 101":        feedPath + "?limit=101",
		"limit text":       feedPath + "?limit=abc",
		"bad cursor":       feedPath + "?cursor=garbage",
		"cursor too large": feedPath + "?cursor=" + strings.Repeat("a", 500),
	}
	for name, path := range bad {
		if rr := call(s, http.MethodGet, path, "", withBearer); rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", name, rr.Code, rr.Body.String())
		}
	}
	rr = call(s, http.MethodGet, feedPath+"?cursor=garbage", "", withBearer)
	if !strings.Contains(rr.Body.String(), "cursor is not valid; use the nextCursor from a previous page") || strings.Contains(rr.Body.String(), "garbage") {
		t.Errorf("cursor message = %s", rr.Body.String())
	}
}

func TestInAppFeedRouteLabelIsTheTemplate(t *testing.T) {
	if got := routeLabel(feedPath); got != "/v1/tenants" {
		t.Errorf("route label = %q, want the collection", got)
	}
	if got := logPath(feedPath); got != "/v1/tenants" {
		t.Errorf("log path = %q", got)
	}
}

// TestInAppFeedEndToEnd drives POST /v1/notify and reads the feed: muted items stay visible with
// their status, paging walks every item once, other people and tenants see nothing, and the
// action links are the ones the email carries.
func TestInAppFeedEndToEnd(t *testing.T) {
	e := newNotifyEnv(t, actionConfig)
	e.setUpTaskify(t)
	e.mustOK(t, http.MethodPut, "/v1/tenants/"+notifyTenant+"/users/u1/preferences", `{"mutedEventTypes":["comment.added"]}`, http.StatusOK)

	withActions := func(m map[string]any) {
		payloadOf(m)["actionUrls"] = map[string]any{"complete": "https://taskify.example/x", "view": "https://taskify.example/t/1"}
	}
	a := e.notify(t, notifyBody("a", "task.assigned", withActions), http.StatusAccepted)
	b := e.notify(t, notifyBody("b", "comment.added", nil), http.StatusAccepted)
	c := e.notify(t, notifyBody("c", "task.assigned", nil), http.StatusAccepted)

	all := e.feed(t, feedPath, http.StatusOK)
	if len(all.Items) != 3 || all.NextCursor != "" {
		t.Fatalf("feed = %+v", all)
	}
	byID := map[string]feedItem{}
	for _, it := range all.Items {
		byID[it.ID] = it
	}
	if it := byID[b.ID]; it.ID == "" || it.DecisionStatus != b.DecisionStatus || it.Title != "Task b" || it.Payload["taskId"] != "b" {
		t.Fatalf("the muted item = %+v (notify said %q)", it, b.DecisionStatus)
	}
	if len(byID[c.ID].Actions) != 0 {
		t.Errorf("an item without actionUrls has actions: %+v", byID[c.ID].Actions)
	}

	stored, ok, err := e.s.eventRepo.(actions.Events).GetForRecipient(context.Background(), notifyTenant, "u1", a.ID)
	if err != nil || !ok {
		t.Fatalf("stored event: %v %v", ok, err)
	}
	want := e.s.actionLinker.Links(stored)
	got := byID[a.ID].Actions
	if len(want) != 2 || len(got) != 2 {
		t.Fatalf("actions = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Key != want[i].Key || got[i].Label != want[i].Label || got[i].URL != want[i].URL {
			t.Errorf("action %d = %+v, want %+v (the same token as the email)", i, got[i], want[i])
		}
	}
	// The complete link is a platform link with a token; opening it needs no key.
	var link string
	for _, act := range got {
		if act.Key == "complete" {
			link = act.URL
		}
	}
	u, err := url.Parse(link)
	if err != nil || !strings.HasPrefix(u.Path, "/v1/actions/") {
		t.Fatalf("complete link = %q", link)
	}
	if rr := call(e.s, http.MethodGet, u.Path, "", nil); rr.Code != http.StatusOK {
		t.Errorf("GET of the action link = %d", rr.Code)
	}
	// Tokens appear in no log line.
	if token := strings.TrimPrefix(u.Path, "/v1/actions/"); strings.Contains(e.logs.String(), token) {
		t.Error("an action token reached the logs")
	}
	for _, secret := range []string{"Task a", "Body for a"} {
		if strings.Contains(e.logs.String(), secret) {
			t.Errorf("%q reached the logs", secret)
		}
	}

	// Paging, one item at a time.
	seen := map[string]bool{}
	path := feedPath + "?limit=1"
	for pages := 0; pages < 5; pages++ {
		p := e.feed(t, path, http.StatusOK)
		for _, it := range p.Items {
			if seen[it.ID] {
				t.Fatalf("%s repeated", it.ID)
			}
			seen[it.ID] = true
		}
		if p.NextCursor == "" {
			break
		}
		path = feedPath + "?limit=1&cursor=" + url.QueryEscape(p.NextCursor)
	}
	if len(seen) != 3 {
		t.Fatalf("paging saw %v", seen)
	}

	// Other people and other tenants never see these items.
	for _, other := range []string{"/v1/tenants/tenant_dev/users/u2/in-app-feed", "/v1/tenants/other_tenant/users/u1/in-app-feed"} {
		if p := e.feed(t, other, http.StatusOK); len(p.Items) != 0 {
			t.Errorf("%s shows %+v", other, p.Items)
		}
	}
}

// TestInAppFeedLeavesCriticalNotificationsAlone: a critical event is in the feed, first, as
// critical and sent, even while the person has that type muted and quiet hours cover the whole
// day. Reading the feed changes nothing, and the next critical event is still delivered inline.
func TestInAppFeedLeavesCriticalNotificationsAlone(t *testing.T) {
	e := newNotifyEnv(t, actionConfig)
	e.setUpTaskify(t)
	e.mustOK(t, http.MethodPut, "/v1/tenants/"+notifyTenant+"/users/u1/preferences",
		`{"quietHours":{"start":"00:00","end":"23:59","timezone":"UTC"},"mutedEventTypes":["task.*"]}`, http.StatusOK)

	std := e.notify(t, notifyBody("std", "task.assigned", nil), http.StatusAccepted)
	time.Sleep(2 * time.Millisecond)
	crit := e.notify(t, criticalBody("fire"), http.StatusAccepted)
	if crit.AttentionClass != "critical" || crit.DecisionStatus != "sent" || len(e.mail.sent()) != 1 {
		t.Fatalf("critical = %+v, %d mails", crit, len(e.mail.sent()))
	}

	repo := e.s.eventRepo.(actions.Events)
	read := func(id string) event.Event {
		evt, ok, err := repo.GetForRecipient(context.Background(), notifyTenant, "u1", id)
		if err != nil || !ok {
			t.Fatalf("stored %s: %v %v", id, ok, err)
		}
		return evt
	}
	before := read(crit.ID)

	for i := 0; i < 3; i++ {
		feed := e.feed(t, feedPath, http.StatusOK)
		if len(feed.Items) != 2 || feed.Items[0].ID != crit.ID || feed.Items[0].AttentionClass != "critical" || feed.Items[0].DecisionStatus != "sent" {
			t.Fatalf("read %d: feed = %+v", i, feed.Items)
		}
		if feed.Items[1].ID != std.ID || feed.Items[1].AttentionClass == "critical" {
			t.Fatalf("read %d: second item = %+v", i, feed.Items[1])
		}
	}
	after := read(crit.ID)
	if after.AttentionClass != before.AttentionClass || after.DecisionState == nil || before.DecisionState == nil || *after.DecisionState != *before.DecisionState {
		t.Fatalf("reading the feed changed the critical event: %+v %+v -> %+v %+v", before.AttentionClass, before.DecisionState, after.AttentionClass, after.DecisionState)
	}

	next := e.notify(t, criticalBody("fire-2"), http.StatusAccepted)
	if next.AttentionClass != "critical" || next.DecisionStatus != "sent" || len(e.mail.sent()) != 2 {
		t.Fatalf("next critical = %+v, %d mails: it must still be delivered inline", next, len(e.mail.sent()))
	}
	if e.modelHits.Load() != 0 {
		t.Errorf("the model was called %d times", e.modelHits.Load())
	}
}
