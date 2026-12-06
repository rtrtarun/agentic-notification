package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/pipeline"
)

const (
	linkBase     = "https://actions.example.test"
	linkViewURL  = "https://taskify.example/t/click-1"
	linkTrackURL = "https://taskify.example/api/ignored"
)

// clickBody is a notification that offers Mark done, Snooze 2h and View, with its own label for
// the first.
func clickBody(key string, mutate func(map[string]any)) string {
	return notifyBody(key, "task.assigned", func(m map[string]any) {
		p := payloadOf(m)
		p["actionUrls"] = map[string]any{"complete": linkTrackURL, "snooze_2h": linkTrackURL, "view": linkViewURL}
		p["actionLabels"] = map[string]any{"complete": "Finish it"}
		if mutate != nil {
			mutate(m)
		}
	})
}

// emailLinks reads the "Label: URL" lines of an email's Actions block, in order.
func emailLinks(t *testing.T, data string) (labels, urls []string) {
	t.Helper()
	data = strings.ReplaceAll(data, "\r\n", "\n")
	i := strings.Index(data, "\nActions\n")
	if i < 0 {
		t.Fatalf("the email has no Actions block: %q", data)
	}
	for _, line := range strings.Split(data[i+len("\nActions\n"):], "\n") {
		label, link, ok := strings.Cut(line, ": ")
		if !ok || !strings.HasPrefix(link, "https://") {
			break
		}
		labels, urls = append(labels, label), append(urls, link)
	}
	return labels, urls
}

// peekTenantJobs reads the tenant jobs that are due at now+after, through a lease of zero length so
// the dispatcher can still claim them. (The memory store has no tenant listing.)
func peekTenantJobs(t *testing.T, e *notifyEnv, after time.Duration) []delivery.Job {
	t.Helper()
	jobs, err := e.s.deliveryStore.ClaimTenant(context.Background(), time.Now().Add(after), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func linkPathOf(t *testing.T, link string) string {
	t.Helper()
	if !strings.HasPrefix(link, linkBase+"/v1/actions/") {
		t.Fatalf("link does not point at the public base URL: %q", link)
	}
	return strings.TrimPrefix(link, linkBase)
}

// runClickFlow is the slice 40b acceptance: notify, an email with links, a GET that changes
// nothing, a POST that redeems, one queued and delivered signed callback, feedback acted and
// snoozed, and a second POST that sends nothing. It also proves no stored job holds a link.
func runClickFlow(t *testing.T, e *notifyEnv, app *fakeApp, storedMessages func() []string) {
	t.Helper()
	got := e.notify(t, clickBody("click-1", nil), http.StatusAccepted)
	if got.AttentionClass != "standard" || got.DecisionStatus != "queued" {
		t.Fatalf("notify = %+v", got)
	}
	stored := storedMessages()
	if len(stored) == 0 {
		t.Fatal("no queued job to inspect")
	}
	for _, m := range stored {
		if strings.Contains(m, "/v1/actions/") || strings.Contains(m, linkTrackURL) {
			t.Fatalf("a stored job message holds a link: %q", m)
		}
	}
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce (email) = %d, %v", n, err)
	}
	msgs := e.mail.sent()
	if len(msgs) != 1 || msgs[0].rcpts[0] != notifyAddr {
		t.Fatalf("mail = %+v", msgs)
	}
	labels, links := emailLinks(t, msgs[0].data)
	if strings.Join(labels, "|") != "Finish it|Snooze 2h|View" {
		t.Fatalf("labels = %v", labels)
	}
	if links[2] != linkViewURL || strings.Contains(strings.Join(links, "\n"), "ignored") {
		t.Fatalf("links = %v", links)
	}
	for _, l := range links[:2] {
		if len(l) > 600 {
			t.Errorf("a link is %d characters", len(l))
		}
	}

	complete, snooze := linkPathOf(t, links[0]), linkPathOf(t, links[1])
	tok := strings.TrimPrefix(complete, "/v1/actions/")
	if rr := call(e.s, http.MethodGet, complete, "", nil); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Finish it") && !strings.Contains(rr.Body.String(), "Mark done") {
		t.Fatalf("GET = %d %s", rr.Code, rr.Body.String())
	}
	if n, _ := e.s.dispatcher.RunOnce(context.Background()); n != 0 || len(app.bodies) != 0 || len(tenantFeedbackRows(t, e.s, notifyTenant)) != 0 {
		t.Fatal("a GET changed something")
	}
	post := func(path string) int {
		csrf := e.s.actions.CSRF(strings.TrimPrefix(path, "/v1/actions/"))
		return call(e.s, http.MethodPost, path, url.Values{actions.FormField: {csrf}}.Encode(), formType).Code
	}
	if code := post(complete); code != http.StatusOK {
		t.Fatalf("POST complete = %d", code)
	}
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce (callback) = %d, %v", n, err)
	}
	if len(app.bodies) != 1 || !strings.Contains(app.bodies[0], `"action":"complete","taskId":"click-1"`) || app.sigs[0] == "" || app.times[0] == "" {
		t.Fatalf("the app received %v %v", app.bodies, app.sigs)
	}
	if code := post(complete); code != http.StatusOK {
		t.Fatalf("second POST = %d", code)
	}
	if n, _ := e.s.dispatcher.RunOnce(context.Background()); n != 0 || len(app.bodies) != 1 {
		t.Fatalf("a replay sent something: %d callbacks", len(app.bodies))
	}
	if code := post(snooze); code != http.StatusOK {
		t.Fatalf("POST snooze = %d", code)
	}
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce (snooze callback) = %d, %v", n, err)
	}
	if len(app.bodies) != 2 || !strings.Contains(app.bodies[1], `"action":"snooze","duration":"2h","taskId":"click-1"`) {
		t.Fatalf("the app received %v", app.bodies)
	}
	rows := tenantFeedbackRows(t, e.s, notifyTenant)
	acted, snoozed := 0, 0
	for _, r := range rows {
		switch r.Action {
		case feedback.SignalActed:
			acted++
		case feedback.SignalSnoozed:
			snoozed++
			if r.SnoozeDuration != "2h" {
				t.Errorf("snooze duration = %q", r.SnoozeDuration)
			}
		}
		if r.EventID != got.ID {
			t.Errorf("signal for %s", r.EventID)
		}
	}
	if acted != 1 || snoozed != 1 || len(rows) != 2 {
		t.Fatalf("signals = %+v", rows)
	}
	if strings.Contains(e.logs.String(), tok) {
		t.Fatal("a token reached the logs")
	}
}

func TestActionLinksEndToEndClickOnMemory(t *testing.T) {
	e := newNotifyEnv(t, actionConfig)
	e.setUpTaskify(t)
	app := newFakeApp(t, 200)
	if _, err := e.s.callbacks.Set(context.Background(), notifyTenant, app.srv.URL+"/hook"); err != nil {
		t.Fatal(err)
	}
	runClickFlow(t, e, app, func() []string {
		out := []string{}
		for _, j := range peekTenantJobs(t, e, 0) {
			out = append(out, j.Message)
		}
		return out
	})
}

// A notification without actionUrls, or with the links unconfigured, is emailed exactly as before.
func TestActionLinksAbsentWhenThereIsNothingToLink(t *testing.T) {
	cases := map[string]struct {
		cfg  func(*config.Config)
		body string
	}{
		"no actionUrls":     {actionConfig, notifyBody("p1", "task.assigned", nil)},
		"links unset":       {nil, clickBody("p2", nil)},
		"no signing secret": {func(c *config.Config) { c.ActionsPublicBaseURL = "" }, clickBody("p3", nil)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newNotifyEnv(t, c.cfg)
			e.setUpTaskify(t)
			e.notify(t, c.body, http.StatusAccepted)
			if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
				t.Fatalf("RunOnce = %d, %v", n, err)
			}
			msgs := e.mail.sent()
			if len(msgs) != 1 || strings.Contains(msgs[0].data, "/v1/actions/") || strings.Contains(msgs[0].data, "Actions\r\n") {
				t.Fatalf("mail = %+v", msgs)
			}
		})
	}
}

// A held (digest) notification has no message, so it has no links and no email.
func TestActionLinksNotMadeForNotificationsThatAreNotDelivered(t *testing.T) {
	e := newNotifyEnv(t, actionConfig)
	e.setUpTaskify(t)
	got := e.notify(t, clickBody("held", func(m map[string]any) { m["channels"] = []any{"digest"} }), http.StatusAccepted)
	if got.DecisionStatus != "digest" {
		t.Fatalf("status = %q", got.DecisionStatus)
	}
	if n, _ := e.s.dispatcher.RunOnce(context.Background()); n != 0 || len(e.mail.sent()) != 0 {
		t.Fatalf("a held notification was emailed: %d jobs", n)
	}
}

// The critical path: a critical tenant event with actionUrls and channels ["digest"] is emailed
// inline, with its links, never queued or held.
func TestCriticalTenantEventIsEmailedInlineWithLinks(t *testing.T) {
	e := newNotifyEnv(t, actionConfig)
	e.setUpTaskify(t)
	body := clickBody("fire", func(m map[string]any) {
		m["channels"] = []any{"digest"}
		payloadOf(m)["priority"] = "p1_critical"
	})
	got := e.notify(t, body, http.StatusAccepted)
	if got.AttentionClass != "critical" || got.DecisionStatus != "sent" {
		t.Fatalf("critical = %+v", got)
	}
	msgs := e.mail.sent()
	if len(msgs) != 1 {
		t.Fatalf("%d inline mails", len(msgs))
	}
	labels, links := emailLinks(t, msgs[0].data)
	if len(labels) != 3 || labels[0] != "Finish it" {
		t.Fatalf("labels = %v", labels)
	}
	if jobs := peekTenantJobs(t, e, time.Hour); len(jobs) != 0 {
		t.Fatalf("a critical event was queued: %+v", jobs)
	}

	// The token in the inline email is the one the stored notification gives (same time, same token).
	stored, ok, err := e.s.eventRepo.(actions.Events).GetForRecipient(context.Background(), notifyTenant, "u1", got.ID)
	if err != nil || !ok {
		t.Fatalf("stored = %v %v", ok, err)
	}
	want, err := e.s.actions.Codec().Mint(notifyTenant, "u1", got.ID, "complete", stored.CreatedAt)
	if err != nil || linkPathOf(t, links[0]) != "/v1/actions/"+want {
		t.Fatalf("inline link differs from the stored notification's token (%v)", err)
	}
	if rr := call(e.s, http.MethodGet, linkPathOf(t, links[0]), "", nil); rr.Code != http.StatusOK {
		t.Fatalf("GET of the inline link = %d", rr.Code)
	}
}

// brokenLinks is a link maker that fails the way the critical path must survive.
type brokenLinks struct{ panics bool }

func (b brokenLinks) Decorate(event.Event, string) string {
	if b.panics {
		panic("link maker failed")
	}
	return ""
}

// setLinks replaces the link maker of the pipeline's tenant events (nil means none).
func setLinks(e *notifyEnv, links pipeline.TenantLinks) {
	e.s.eventPipeline.WithTenants(pipeline.Tenants{
		Rules: e.s.tenantRules, Preferences: e.s.tenantPreferences, Contacts: e.s.contacts, EmailConfigured: true, Links: links,
	})
}

// failingDecorator is a send-time link maker whose lookup fails.
type failingDecorator struct{}

func (failingDecorator) Decorate(context.Context, delivery.Job, string) (string, error) {
	return "", errors.New("notification store unavailable")
}

// With a link maker that fails, or links unconfigured, the critical email still goes out inline,
// without links.
func TestCriticalTenantEmailGoesOutWhenLinksFailOrAreUnset(t *testing.T) {
	critical := func(key string) string {
		return clickBody(key, func(m map[string]any) { payloadOf(m)["priority"] = "p1_critical" })
	}
	cases := map[string]func(*notifyEnv){
		"maker panics":          func(e *notifyEnv) { setLinks(e, brokenLinks{panics: true}) },
		"maker returns nothing": func(e *notifyEnv) { setLinks(e, brokenLinks{}) },
		"unconfigured":          func(e *notifyEnv) { setLinks(e, nil) },
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			e := newNotifyEnv(t, actionConfig)
			e.setUpTaskify(t)
			breakIt(e)
			got := e.notify(t, critical("fire-"+strings.ReplaceAll(name, " ", "-")), http.StatusAccepted)
			if got.AttentionClass != "critical" || got.DecisionStatus != "sent" {
				t.Fatalf("critical = %+v", got)
			}
			msgs := e.mail.sent()
			if len(msgs) != 1 || strings.Contains(msgs[0].data, "/v1/actions/") || !strings.Contains(msgs[0].data, "Body for fire") {
				t.Fatalf("mail = %+v", msgs)
			}
		})
	}
}

// A queued email whose notification cannot be read is retried, not sent without its links.
func TestQueuedEmailWaitsWhenItsLinksCannotBeMade(t *testing.T) {
	e := newNotifyEnv(t, actionConfig)
	e.setUpTaskify(t)
	e.notify(t, clickBody("retry", nil), http.StatusAccepted)
	e.s.dispatcher.WithDecorator(failingDecorator{})
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if len(e.mail.sent()) != 0 {
		t.Fatal("the email was sent without its links")
	}
	jobs := peekTenantJobs(t, e, time.Hour)
	if len(jobs) != 1 || strings.Contains(jobs[0].LastError, "/v1/actions/") || !strings.Contains(jobs[0].LastError, "decorate message") {
		t.Fatalf("jobs = %+v", jobs)
	}
}
