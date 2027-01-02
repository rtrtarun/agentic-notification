package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const dailyDigestPrefs = `{"quietHours":{"enabled":false,"start":"22:00","end":"07:00","timezone":"UTC"},"mutedSources":[],"mutedRepositories":["acme/docs"],` +
	`"digest":{"every":"daily","at":"09:00","channels":["email","slack"]}}`

// A saved schedule gives a next due time. At that time the runner makes the digest and queues one
// email and one Slack message for the person. A critical event from the same time is not in the
// digest. (Inline delivery of a critical event is proved by
// TestPersonalDigestRunDoesNotDelayInlineCritical.)
func TestAPersonalDigestIsDeliveredOnScheduleByEmailAndSlack(t *testing.T) {
	slack := newPersonalSlack(t)
	e, person := personalEnv(t, slack, true)
	starEvents(e.s, 3)
	webhook(e.s, "security_advisory", "sec-sched", securityPayload)
	mailsBefore := len(e.mail.sent())

	put := call(e.s, http.MethodPut, "/api/me/preferences", dailyDigestPrefs, person.apply(true))
	if put.Code != http.StatusOK || !strings.Contains(put.Body.String(), `"channels":["email","slack"]`) {
		t.Fatalf("save = %d %s", put.Code, put.Body.String())
	}
	var listed struct {
		Schedule struct {
			Every string `json:"every"`
			At    string `json:"at"`
		} `json:"schedule"`
		NextDueAt *time.Time `json:"nextDueAt"`
	}
	got := call(e.s, http.MethodGet, "/api/digests?scope=me", "", person.apply(false))
	if err := json.Unmarshal(got.Body.Bytes(), &listed); err != nil || listed.Schedule.Every != "daily" || listed.NextDueAt == nil || !listed.NextDueAt.After(time.Now()) {
		t.Fatalf("list = %d %s (%v)", got.Code, got.Body.String(), err)
	}

	// Move the runner clock to the due time. The row is claimed, the digest made and queued.
	due := *listed.NextDueAt
	e.s.personalDigests.WithClock(func() time.Time { return due })
	if err := e.s.personalDigests.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v; want one email and one Slack message", n, err)
	}
	mails := e.mail.sent()
	if len(mails)-mailsBefore != 1 || mails[len(mails)-1].rcpts[0] != personEmail {
		t.Fatalf("mail = %+v", mails)
	}
	if dms := slack.sent(); len(dms) != 1 || dms[0] != personSlack {
		t.Fatalf("slack = %v", dms)
	}
	mine := call(e.s, http.MethodGet, "/api/digests?scope=me", "", person.apply(false)).Body.String()
	if strings.Count(mine, `"userId"`) != 1 || strings.Contains(mine, "security") {
		t.Fatalf("one personal digest, with no critical event: %s", mine)
	}
	if strings.Contains(e.logs.String(), personEmail) || strings.Contains(e.logs.String(), personSlack) {
		t.Fatal("a log holds an address")
	}
	// The next digest is a day later, so a second tick at the same time sends nothing.
	if err := e.s.personalDigests.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.s.dispatcher.RunOnce(context.Background()); n != 0 {
		t.Fatalf("a second run sent %d messages", n)
	}
	next := call(e.s, http.MethodGet, "/api/digests?scope=me", "", person.apply(false)).Body.String()
	if !strings.Contains(next, due.Add(24*time.Hour).UTC().Format("2006-01-02T15:04:05Z")) {
		t.Fatalf("next due must be a day later than %v: %s", due, next)
	}
}

func TestTheWorkspaceDigestAndRoutesAreUnchangedByPersonalSchedules(t *testing.T) {
	e, person := personalEnv(t, newPersonalSlack(t), true)
	starEvents(e.s, 2)
	call(e.s, http.MethodPut, "/api/me/preferences", dailyDigestPrefs, person.apply(true))
	ws := call(e.s, http.MethodPost, "/api/digests/generate", "", withKey)
	if digestCount(t, ws.Body.String()) != 2 {
		t.Fatalf("the workspace digest covers everything: %s", ws.Body.String())
	}
	// The workspace preferences never hold a schedule.
	wsPrefs := call(e.s, http.MethodPut, "/api/preferences", dailyDigestPrefs, withKey)
	if wsPrefs.Code != http.StatusOK || !strings.Contains(wsPrefs.Body.String(), `"every":"off"`) {
		t.Fatalf("workspace preferences = %d %s", wsPrefs.Code, wsPrefs.Body.String())
	}
}

func TestSavingAnInvalidScheduleNamesTheFieldAndSavesNothing(t *testing.T) {
	e, person := personalEnv(t, newPersonalSlack(t), true)
	for field, digest := range map[string]string{
		"digest.at":       `{"every":"daily","at":"9am","channels":["email"]}`,
		"digest.channels": `{"every":"daily","at":"09:00","channels":["sms"]}`,
		"digest.every":    `{"every":"hourly","at":"09:00","channels":["email"]}`,
		"digest.weekday":  `{"every":"weekly","at":"09:00","channels":["email"]}`,
	} {
		body := `{"quietHours":{"enabled":false,"start":"22:00","end":"07:00","timezone":"UTC"},"mutedSources":[],"mutedRepositories":[],"digest":` + digest + `}`
		rr := call(e.s, http.MethodPut, "/api/me/preferences", body, person.apply(true))
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), field) {
			t.Errorf("%s: %d %s", field, rr.Code, rr.Body.String())
		}
	}
	if rr := call(e.s, http.MethodPut, "/api/me/preferences", dailyDigestPrefs, person.apply(false)); rr.Code != http.StatusForbidden {
		t.Errorf("a save without the CSRF token = %d, want 403", rr.Code)
	}
	if got := call(e.s, http.MethodGet, "/api/digests?scope=me", "", person.apply(false)); !strings.Contains(got.Body.String(), `"nextDueAt":null`) {
		t.Fatalf("nothing was saved, so there is no due time: %s", got.Body.String())
	}
	if rr := call(e.s, http.MethodGet, "/api/digests?scope=me", "", withKey); rr.Code != http.StatusBadRequest {
		t.Errorf("a service key = %d, want 400", rr.Code)
	}
}

func TestSwitchingTheDigestOffRemovesTheDueTime(t *testing.T) {
	e, person := personalEnv(t, newPersonalSlack(t), true)
	call(e.s, http.MethodPut, "/api/me/preferences", dailyDigestPrefs, person.apply(true))
	off := strings.Replace(dailyDigestPrefs, `"every":"daily"`, `"every":"off"`, 1)
	if rr := call(e.s, http.MethodPut, "/api/me/preferences", off, person.apply(true)); rr.Code != http.StatusOK {
		t.Fatalf("save = %d %s", rr.Code, rr.Body.String())
	}
	if got := call(e.s, http.MethodGet, "/api/digests?scope=me", "", person.apply(false)); !strings.Contains(got.Body.String(), `"nextDueAt":null`) {
		t.Fatalf("list = %s", got.Body.String())
	}
}

// deliver=true sends the digest now to the channels of the schedule. With the switch off it
// answers 409, and it allows one request in a minute for each person.
func TestDeliverNowSendsOnceAndRespectsTheSwitchAndTheLimit(t *testing.T) {
	slack := newPersonalSlack(t)
	e, person := personalEnv(t, slack, true)
	starEvents(e.s, 2)
	call(e.s, http.MethodPut, "/api/me/preferences", dailyDigestPrefs, person.apply(true))

	rr := call(e.s, http.MethodPost, "/api/digests/generate?scope=me&deliver=true", "", person.apply(true))
	if rr.Code != http.StatusCreated || !strings.Contains(rr.Body.String(), `"delivered":["email","slack"]`) {
		t.Fatalf("deliver = %d %s", rr.Code, rr.Body.String())
	}
	if n, err := e.s.dispatcher.RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	again := call(e.s, http.MethodPost, "/api/digests/generate?scope=me&deliver=true", "", person.apply(true))
	if again.Code != http.StatusTooManyRequests || again.Header().Get("Retry-After") == "" {
		t.Fatalf("second deliver = %d %s", again.Code, again.Body.String())
	}
	// Without deliver the digest is only stored, as before.
	plain := call(e.s, http.MethodPost, "/api/digests/generate?scope=me", "", person.apply(true))
	if plain.Code == http.StatusCreated && strings.Contains(plain.Body.String(), "delivered") {
		t.Fatalf("a plain request must not deliver: %s", plain.Body.String())
	}
}

func TestDeliverNowWithTheSwitchOffAnswers409AndMakesNoDigest(t *testing.T) {
	e, person := personalEnv(t, newPersonalSlack(t), false)
	starEvents(e.s, 2)
	rr := call(e.s, http.MethodPost, "/api/digests/generate?scope=me&deliver=true", "", person.apply(true))
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "personal delivery is off") {
		t.Fatalf("deliver = %d %s", rr.Code, rr.Body.String())
	}
	if list := call(e.s, http.MethodGet, "/api/digests?scope=me", "", person.apply(false)); strings.Contains(list.Body.String(), `"userId"`) {
		t.Fatalf("no digest may be made: %s", list.Body.String())
	}
}
