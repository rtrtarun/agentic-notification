package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// quietOverDuePrefs has a daily digest at 09:00 and quiet hours from 08:00 to 10:00, so the due
// time moves to 10:00.
const quietOverDuePrefs = `{"quietHours":{"enabled":true,"start":"08:00","end":"10:00","timezone":"UTC"},"mutedSources":["github"],"mutedRepositories":[],` +
	`"digest":{"every":"daily","at":"09:00","channels":["email"]}}`

// noQueuedCritical fails when a queued (not inline) job holds a critical event. An inline
// delivery is logged as a job with Direct set, and that is allowed.
func noQueuedCritical(t *testing.T, s *Server) {
	t.Helper()
	jobs, err := s.deliveryStore.List(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		if j.Class == "critical" && !j.Direct {
			t.Errorf("a critical event was queued, not sent inline: %+v", j)
		}
	}
}

// A person has a daily digest and a quiet window over the due time. A critical event is sent at
// once, before the digest run and before the digest time. The run then leaves it out and queues no
// critical job.
func TestPersonalDigestRunDoesNotDelayInlineCritical(t *testing.T) {
	e, person := personalEnv(t, newPersonalSlack(t), true)
	starEvents(e.s, 2)
	put := call(e.s, http.MethodPut, "/api/me/preferences", quietOverDuePrefs, person.apply(true))
	if put.Code != http.StatusOK {
		t.Fatalf("save = %d %s", put.Code, put.Body.String())
	}
	list := call(e.s, http.MethodGet, "/api/digests?scope=me", "", person.apply(false)).Body.String()
	if !strings.Contains(list, `"nextDueAt":"`) {
		t.Fatalf("no due time: %s", list)
	}

	before := len(e.mail.sent())
	started := time.Now()
	rr := webhook(e.s, "security_advisory", "sec-inline", securityPayload)
	if rr.Code != http.StatusAccepted && rr.Code != http.StatusOK {
		t.Fatalf("critical webhook = %d %s", rr.Code, rr.Body.String())
	}
	if got := len(e.mail.sent()) - before; got != 1 {
		t.Fatalf("the critical event must be sent inline, before the run and before the digest time; mails = %d", got)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatal("the inline send waited")
	}
	noQueuedCritical(t, e.s)

	// The digest time has not come. Nothing is made until then.
	if err := e.s.personalDigests.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mine := call(e.s, http.MethodGet, "/api/digests?scope=me", "", person.apply(false)).Body.String(); strings.Contains(mine, `"userId"`) {
		t.Fatalf("a digest was made before its time: %s", mine)
	}

	// The run at the due time leaves the critical event out and queues no critical job.
	var listed struct {
		NextDueAt time.Time `json:"nextDueAt"`
	}
	if err := json.Unmarshal(call(e.s, http.MethodGet, "/api/digests?scope=me", "", person.apply(false)).Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	e.s.personalDigests.WithClock(func() time.Time { return listed.NextDueAt })
	if err := e.s.personalDigests.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mine := call(e.s, http.MethodGet, "/api/digests?scope=me", "", person.apply(false)).Body.String(); strings.Contains(mine, "security") {
		t.Fatalf("the critical event is in the digest: %s", mine)
	}
	noQueuedCritical(t, e.s)
	if _, err := e.s.dispatcher.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	noQueuedCritical(t, e.s)
}

// deliver=true refused with 409 (switch off) or 429 (the one-minute limit) changes nothing for a
// critical event: it is still sent inline afterwards, with no queued critical job.
func TestDeliverTrueCannotMuteOrBlockCritical(t *testing.T) {
	t.Run("switch off answers 409", func(t *testing.T) {
		e, person := personalEnv(t, newPersonalSlack(t), false)
		starEvents(e.s, 1)
		call(e.s, http.MethodPut, "/api/me/preferences", quietOverDuePrefs, person.apply(true))
		rr := call(e.s, http.MethodPost, "/api/digests/generate?scope=me&deliver=true", "", person.apply(true))
		if rr.Code != http.StatusConflict {
			t.Fatalf("deliver = %d %s", rr.Code, rr.Body.String())
		}
		assertCriticalStillInline(t, e)
	})
	t.Run("the one-minute limit answers 429", func(t *testing.T) {
		e, person := personalEnv(t, newPersonalSlack(t), true)
		starEvents(e.s, 2)
		call(e.s, http.MethodPut, "/api/me/preferences", dailyDigestPrefs, person.apply(true))
		if rr := call(e.s, http.MethodPost, "/api/digests/generate?scope=me&deliver=true", "", person.apply(true)); rr.Code != http.StatusCreated {
			t.Fatalf("first = %d %s", rr.Code, rr.Body.String())
		}
		if rr := call(e.s, http.MethodPost, "/api/digests/generate?scope=me&deliver=true", "", person.apply(true)); rr.Code != http.StatusTooManyRequests {
			t.Fatalf("second = %d %s", rr.Code, rr.Body.String())
		}
		assertCriticalStillInline(t, e)
	})
}

func assertCriticalStillInline(t *testing.T, e *notifyEnv) {
	t.Helper()
	before := len(e.mail.sent())
	rr := webhook(e.s, "security_advisory", "sec-after-refusal", securityPayload)
	if rr.Code != http.StatusAccepted && rr.Code != http.StatusOK {
		t.Fatalf("critical webhook = %d %s", rr.Code, rr.Body.String())
	}
	if got := len(e.mail.sent()) - before; got != 1 {
		t.Fatalf("a refused deliver request must not change inline critical delivery; mails = %d", got)
	}
	noQueuedCritical(t, e.s)
}
