package server

import (
	"context"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"net/http"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/feedback"
)

// Free text a caller has stored is cleaned too, or PostgreSQL would refuse the write with a 500.
func TestStoredFreeTextLosesNULCharacters(t *testing.T) {
	s := agentServer(t)
	if rr := post(t, s, `{"id":"ft-1","traceId":"run-ft","eventType":"agent.plan"}`); rr.Code != http.StatusAccepted {
		t.Fatalf("event: %d %s", rr.Code, rr.Body.String())
	}
	for _, c := range []struct {
		method, path, body string
		status             int
		want               []string
	}{
		{http.MethodPost, "/feedback", `{"eventId":"ft-1","action":"reply","reason":"\u0000"}`, 400, []string{"a reply needs text"}},
		{http.MethodPost, "/api/overrides", `{"mode":"never","source":"git\u0000lab","note":"noi\u0000sy"}`, 201,
			[]string{`"source":"gitlab"`, `"note":"noisy"`}},
		{http.MethodPost, "/api/rules", `{"name":"nul\u0000 rule","description":"de\u0000sc","when":{"source":"git\u0000lab",` +
			`"eventType":"pu\u0000sh","repository":"acme/\u0000*","payloadMatch":[{"field":"ti\u0000tle","op":"e\u0000q","value":"do\u0000wn"}]},` +
			`"then":{"attentionClass":"stan\u0000dard","reason":"it is\u0000 down","channels":["sm\u0000s"]}}`, 201,
			[]string{`"name":"nul rule"`, `"description":"desc"`, `"source":"gitlab"`, `"eventType":"push"`, `"repository":"acme/*"`,
				`"field":"title"`, `"value":"down"`, `"reason":"it is down"`, `"channels":["sms"]`}},
		{http.MethodPost, "/api/rules/test", `{"source":"git\u0000lab","eventType":"pu\u0000sh","repository":"acme/\u0000api",` +
			`"payload":{"tit\u0000le":"do\u0000wn"}}`, 200, []string{`"matchedRule":"nul rule"`}},
		{http.MethodPut, "/api/preferences", `{"quietHours":{"enabled":false,"start":"22:00","end":"07:00"},` +
			`"mutedSources":["Git\u0000Hub"],"mutedRepositories":["acme/\u0000api"]}`, 200,
			[]string{`"mutedSources":["github"]`, `"mutedRepositories":["acme/api"]`}},
		{http.MethodPost, "/api/users", `{"email":"nul@example.com","name":"Nu\u0000l","role":"member"}`, 201, []string{`"name":"Nul"`}},
	} {
		rr := call(s, c.method, c.path, c.body, withKey)
		if rr.Code != c.status {
			t.Fatalf("%s %s: %d %s", c.method, c.path, rr.Code, rr.Body.String())
		}
		for _, want := range c.want {
			if !strings.Contains(rr.Body.String(), want) {
				t.Fatalf("%s %s: want %s in %s", c.method, c.path, want, rr.Body.String())
			}
		}
	}

	if rr := call(s, http.MethodPost, "/feedback", `{"eventId":"ft-1","action":"reply","reason":"o\u0000k"}`, withKey); rr.Code != http.StatusAccepted {
		t.Fatalf("reply: %d %s", rr.Code, rr.Body.String())
	}
	rows, err := s.feedbackStore.List(context.Background(), feedback.Filter{EventID: "ft-1"})
	if err != nil || len(rows) != 1 || rows[0].Reason != "ok" {
		t.Fatalf("stored feedback %#v %v", rows, err)
	}
}

// A lone surrogate escape is refused by PostgreSQL too. encoding/json already decodes it to U+FFFD;
// this pins that, because the Java service has to do the same by hand.
func TestALoneSurrogateEscapeIsStoredAsTheReplacementCharacter(t *testing.T) {
	s := agentServer(t)
	rr := post(t, s, `{"id":"sur-1","traceId":"run-sur","eventType":"agent.alarm","repository":"acme/\ud800api",`+
		`"payload":{"k\udc00":"v\ud800"}}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	stored, err := eventtest.All(context.Background(), s.eventRepo)
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored %d, %v", len(stored), err)
	}
	if got := stored[0]; got.Repository != "acme/\ufffdapi" || got.Payload["k\ufffd"] != "v\ufffd" {
		t.Fatalf("stored %+q %+q", got.Repository, got.Payload)
	}
}
