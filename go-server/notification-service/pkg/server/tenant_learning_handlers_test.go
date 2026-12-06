package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

const suggestionsPath = "/v1/learning/suggestions"

type suggestionAnswer struct {
	Suggestion  suggestionBody   `json:"suggestion"`
	Suggestions []suggestionBody `json:"suggestions"`
	Error       string           `json:"error"`
}

type suggestionBody struct {
	ID           string `json:"id"`
	TenantID     string `json:"tenantId"`
	EventPattern struct {
		Source    string `json:"source"`
		EventType string `json:"eventType"`
	} `json:"eventPattern"`
	Delta           int    `json:"delta"`
	Status          string `json:"status"`
	DecidedBy       string `json:"decidedBy"`
	ClaimedEvidence struct {
		SignalCount int    `json:"signalCount"`
		Rationale   string `json:"rationale"`
		Note        string `json:"note"`
	} `json:"claimedEvidence"`
	CountedEvidence struct {
		Positive, Negative, Snoozed, Signals, People, WindowDays int
	} `json:"countedEvidence"`
}

func suggestion(eventType string, delta int) string {
	b, _ := json.Marshal(map[string]any{
		"tenantId": notifyTenant, "eventPattern": map[string]any{"eventType": eventType}, "delta": delta,
		"signalCount": 40, "rationale": "people dismiss these quickly",
	})
	return string(b)
}

func decision(tenantID, what string) string {
	return `{"tenantId":"` + tenantID + `","decision":"` + what + `","decidedBy":"Asha (admin)"}`
}

func (e *notifyEnv) suggest(t *testing.T, body string, want int) suggestionBody {
	t.Helper()
	rr := e.do(http.MethodPost, suggestionsPath, body)
	if rr.Code != want {
		t.Fatalf("POST suggestions = %d %s, want %d", rr.Code, rr.Body.String(), want)
	}
	var out suggestionAnswer
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return out.Suggestion
}

func (e *notifyEnv) decide(t *testing.T, tenantID, id, what string, want int) suggestionBody {
	t.Helper()
	rr := e.do(http.MethodPost, suggestionsPath+"/"+id+"/decision", decision(tenantID, what))
	if rr.Code != want {
		t.Fatalf("decision %s = %d %s, want %d", what, rr.Code, rr.Body.String(), want)
	}
	var out suggestionAnswer
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return out.Suggestion
}

func (e *notifyEnv) suggestions(t *testing.T, query string) []suggestionBody {
	t.Helper()
	rr := e.do(http.MethodGet, suggestionsPath+query, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET suggestions%s = %d %s", query, rr.Code, rr.Body.String())
	}
	var out suggestionAnswer
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || out.Suggestions == nil {
		t.Fatalf("decode %s: %v", rr.Body.String(), err)
	}
	return out.Suggestions
}

// stored is the tenant event with this id, as the event store holds it.
func (e *notifyEnv) stored(t *testing.T, id string) event.Event {
	t.Helper()
	evt, ok, err := e.s.eventRepo.(feedback.TenantEvents).GetForRecipient(context.Background(), notifyTenant, "u1", id)
	if err != nil || !ok {
		// Another tenant's event, in the tests that send one.
		evt, ok, err = e.s.eventRepo.(feedback.TenantEvents).GetForRecipient(context.Background(), "other_app", "u1", id)
	}
	if err != nil || !ok {
		t.Fatalf("event %s not stored: %v", id, err)
	}
	return evt
}

func TestV1LearningNeedsTheKeyAndKnowsItsMethods(t *testing.T) {
	e := newNotifyEnv(t, nil)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, suggestionsPath, suggestion("task.assigned", -5)},
		{http.MethodGet, suggestionsPath + "?tenantId=" + notifyTenant, ""},
		{http.MethodPost, suggestionsPath + "/ta-x/decision", decision(notifyTenant, "approve")},
	} {
		if rr := call(e.s, c.method, c.path, c.body, nil); rr.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a key = %d", c.method, c.path, rr.Code)
		}
	}
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{http.MethodDelete, suggestionsPath, http.StatusMethodNotAllowed},
		{http.MethodPut, suggestionsPath, http.StatusMethodNotAllowed},
		{http.MethodGet, suggestionsPath + "/ta-x/decision", http.StatusMethodNotAllowed},
		{http.MethodPost, suggestionsPath + "/ta-x", http.StatusNotFound},
		{http.MethodPost, suggestionsPath + "/ta-x/approve", http.StatusNotFound},
	} {
		if rr := e.do(c.method, c.path, ""); rr.Code != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, rr.Code, c.want)
		}
	}
	// The console's session is not a way in: /v1 is for the app's backend.
	if rr := call(e.s, http.MethodGet, suggestionsPath+"?tenantId="+notifyTenant, "", withKey); rr.Code != http.StatusOK {
		t.Errorf("the API key by header = %d", rr.Code)
	}
}

func TestV1LearningSubmitListAndDecideEndToEnd(t *testing.T) {
	e := newNotifyEnv(t, nil)
	e.setUpTaskify(t)

	before := e.notify(t, notifyBody("before", "task.assigned", nil), http.StatusAccepted)
	if before.AttentionClass != "standard" || before.DecisionStatus != "queued" {
		t.Fatalf("before = %+v", before)
	}

	s := e.suggest(t, suggestion("task.assigned", -20), http.StatusCreated)
	if s.Status != "PENDING_APPROVAL" || s.EventPattern.Source != appnotifyDefaultSource || s.TenantID != notifyTenant || s.Delta != -20 ||
		!strings.HasPrefix(s.ID, "ta-") || s.ClaimedEvidence.SignalCount != 40 || s.ClaimedEvidence.Note != "claimed by the app" || s.CountedEvidence.WindowDays != 30 {
		t.Fatalf("suggestion = %+v", s)
	}
	if again := e.suggest(t, suggestion("task.assigned", -20), http.StatusCreated); again.ID != s.ID {
		t.Fatalf("an identical repeat = %+v", again)
	}
	e.suggest(t, suggestion("task.assigned", -10), http.StatusConflict)
	if list := e.suggestions(t, "?tenantId="+notifyTenant); len(list) != 1 || list[0].Status != "PENDING_APPROVAL" {
		t.Fatalf("list = %+v", list)
	}

	// Nothing changes until the admin approves.
	pending := e.notify(t, notifyBody("pending", "task.assigned", nil), http.StatusAccepted)
	if pending.AttentionClass != "standard" || e.stored(t, pending.ID).DecisionState.ModelVersion != attention.ModelHeuristic {
		t.Fatalf("a pending suggestion changed an event: %+v", pending)
	}

	approved := e.decide(t, notifyTenant, s.ID, "approve", http.StatusOK)
	if approved.Status != "APPROVED" || approved.DecidedBy != "Asha (admin)" {
		t.Fatalf("approved = %+v", approved)
	}
	e.decide(t, notifyTenant, s.ID, "approve", http.StatusConflict)
	e.suggest(t, suggestion("task.assigned", -20), http.StatusConflict)

	after := e.notify(t, notifyBody("after", "task.assigned", nil), http.StatusAccepted)
	state := e.stored(t, after.ID).DecisionState
	if after.AttentionClass != "background" || after.DecisionStatus != "digest" || state.ModelVersion != "heuristic-v1+tuned-1" || !strings.Contains(state.Reason, "learned adjustment -20") {
		t.Fatalf("after approval = %+v, state %+v", after, state)
	}
	if strings.Contains(state.Reason, "dismiss") {
		t.Fatalf("the app's words reached the event's reasons: %q", state.Reason)
	}
	// Another event type of the same tenant, and another tenant's event of this type, are untouched.
	if other := e.notify(t, notifyBody("other", "task.commented", nil), http.StatusAccepted); other.AttentionClass != "standard" {
		t.Fatalf("another event type = %+v", other)
	}
	e.mustOK(t, http.MethodPut, "/v1/tenants/other_app/users/u1/contact", `{"email":"`+notifyAddr+`"}`, http.StatusOK)
	foreign := e.notify(t, notifyBody("foreign", "task.assigned", func(m map[string]any) { m["tenantId"] = "other_app" }), http.StatusAccepted)
	if foreign.AttentionClass != "standard" || e.stored(t, foreign.ID).DecisionState.ModelVersion != attention.ModelHeuristic {
		t.Fatalf("another tenant's event = %+v", foreign)
	}
	// The workspace's own heuristic is untouched too.
	c, err := e.s.classifier.Classify(context.Background(), event.Event{Source: "taskify", EventType: "task.assigned", AttentionClass: event.AttentionStandard, Payload: map[string]any{}})
	if err != nil || c.Score != 50 || c.Model != attention.ModelHeuristic {
		t.Fatalf("a workspace event = %+v %v", c, err)
	}

	retired := e.decide(t, notifyTenant, s.ID, "retire", http.StatusOK)
	if retired.Status != "RETIRED" {
		t.Fatalf("retired = %+v", retired)
	}
	back := e.notify(t, notifyBody("back", "task.assigned", nil), http.StatusAccepted)
	if back.AttentionClass != "standard" || e.stored(t, back.ID).DecisionState.ModelVersion != attention.ModelHeuristic {
		t.Fatalf("after retire = %+v", back)
	}
	e.decide(t, notifyTenant, s.ID, "retire", http.StatusConflict)
	if list := e.suggestions(t, "?tenantId="+notifyTenant+"&status=RETIRED"); len(list) != 1 {
		t.Fatalf("retired list = %+v", list)
	}
	if list := e.suggestions(t, "?tenantId="+notifyTenant+"&status=APPROVED"); len(list) != 0 {
		t.Fatalf("approved list = %+v", list)
	}
	// Retired ones can be proposed again with new values.
	again := e.suggest(t, suggestion("task.assigned", 5), http.StatusCreated)
	if again.ID != s.ID || again.Status != "PENDING_APPROVAL" || again.Delta != 5 {
		t.Fatalf("proposed again = %+v", again)
	}
	e.decide(t, notifyTenant, s.ID, "reject", http.StatusOK)
}

// appnotifyDefaultSource is what an omitted source must become: /v1/notify's own default.
const appnotifyDefaultSource = "taskify"

func TestV1LearningCriticalEventsStayCriticalWhateverIsApproved(t *testing.T) {
	for name, delta := range map[string]int{"minus 20": -20, "plus 20": 20} {
		t.Run(name, func(t *testing.T) {
			e := newNotifyEnv(t, nil)
			e.setUpTaskify(t)
			s := e.suggest(t, suggestion("task.updated", delta), http.StatusCreated)
			e.decide(t, notifyTenant, s.ID, "approve", http.StatusOK)

			crit := e.notify(t, notifyBody("fire", "task.updated", func(m map[string]any) { payloadOf(m)["priority"] = "p1_critical" }), http.StatusAccepted)
			if crit.AttentionClass != "critical" || crit.DecisionStatus != "sent" {
				t.Fatalf("critical = %+v", crit)
			}
			if msgs := e.mail.sent(); len(msgs) != 1 || strings.Join(msgs[0].rcpts, ",") != notifyAddr {
				t.Fatalf("inline mail = %+v", msgs)
			}
			state := e.stored(t, crit.ID).DecisionState
			if state.ModelVersion != "" || strings.Contains(state.Reason, "learned adjustment") {
				t.Fatalf("a critical event carries learning: %+v", state)
			}
			if e.modelHits.Load() != 0 {
				t.Fatalf("the model was called %d times", e.modelHits.Load())
			}
			// A standard event of the same type is shifted, and never becomes critical.
			std := e.notify(t, notifyBody("std", "task.updated", nil), http.StatusAccepted)
			if std.AttentionClass == "critical" {
				t.Fatalf("a standard event became critical: %+v", std)
			}
			if got := e.stored(t, std.ID).DecisionState.ModelVersion; got != "heuristic-v1+tuned-1" {
				t.Fatalf("standard event model = %q", got)
			}
		})
	}
}

func TestV1LearningRefusalsNameTheFieldAndStoreNothing(t *testing.T) {
	e := newNotifyEnv(t, func(c *config.Config) { c.MaxBodyBytes = 4096 })
	good := func(mutate func(map[string]any)) string {
		m := map[string]any{"tenantId": notifyTenant, "eventPattern": map[string]any{"source": "taskify", "eventType": "task.assigned"}, "delta": -5, "signalCount": 3, "rationale": "private words"}
		mutate(m)
		b, _ := json.Marshal(m)
		return string(b)
	}
	pattern := func(m map[string]any) map[string]any { return m["eventPattern"].(map[string]any) }
	for name, c := range map[string]struct {
		body string
		want string
	}{
		"no tenant":           {good(func(m map[string]any) { delete(m, "tenantId") }), "tenantId"},
		"default tenant":      {good(func(m map[string]any) { m["tenantId"] = "Default" }), "reserved"},
		"no event type":       {good(func(m map[string]any) { delete(pattern(m), "eventType") }), "eventType"},
		"bad source":          {good(func(m map[string]any) { pattern(m)["source"] = "Bad Source" }), "source"},
		"zero delta":          {good(func(m map[string]any) { m["delta"] = 0 }), "delta"},
		"missing delta":       {good(func(m map[string]any) { delete(m, "delta") }), "delta"},
		"delta over":          {good(func(m map[string]any) { m["delta"] = 21 }), "delta"},
		"delta under":         {good(func(m map[string]any) { m["delta"] = -21 }), "delta"},
		"fractional delta":    {good(func(m map[string]any) { m["delta"] = 1.5 }), "invalid"},
		"negative count":      {good(func(m map[string]any) { m["signalCount"] = -1 }), "signalCount"},
		"long rationale":      {good(func(m map[string]any) { m["rationale"] = strings.Repeat("x", 1001) }), "rationale"},
		"unknown key":         {good(func(m map[string]any) { m["priority"] = "high" }), "unknown field"},
		"unknown pattern key": {good(func(m map[string]any) { pattern(m)["repository"] = "board" }), "unknown field"},
		"not json":            {`nope`, "invalid"},
	} {
		rr := e.do(http.MethodPost, suggestionsPath, c.body)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), c.want) {
			t.Errorf("%s = %d %s, want a 400 naming %q", name, rr.Code, rr.Body.String(), c.want)
		}
		if strings.Contains(rr.Body.String(), "private words") {
			t.Errorf("%s: the answer repeats the rationale", name)
		}
	}
	big := good(func(m map[string]any) { m["rationale"] = strings.Repeat("y", 5000) })
	if rr := e.do(http.MethodPost, suggestionsPath, big); rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a large body = %d", rr.Code)
	}
	if list := e.suggestions(t, "?tenantId="+notifyTenant); len(list) != 0 {
		t.Fatalf("a refused request stored %+v", list)
	}

	for name, c := range map[string]struct{ path, body string }{
		"no tenant":      {"/ta-x/decision", `{"decision":"approve","decidedBy":"A"}`},
		"default tenant": {"/ta-x/decision", `{"tenantId":"default","decision":"approve","decidedBy":"A"}`},
		"bad decision":   {"/ta-x/decision", `{"tenantId":"` + notifyTenant + `","decision":"delete","decidedBy":"A"}`},
		"no decidedBy":   {"/ta-x/decision", `{"tenantId":"` + notifyTenant + `","decision":"approve"}`},
		"long decidedBy": {"/ta-x/decision", `{"tenantId":"` + notifyTenant + `","decision":"approve","decidedBy":"` + strings.Repeat("a", 129) + `"}`},
		"unknown key":    {"/ta-x/decision", `{"tenantId":"` + notifyTenant + `","decision":"approve","decidedBy":"A","force":true}`},
	} {
		if rr := e.do(http.MethodPost, suggestionsPath+c.path, c.body); rr.Code != http.StatusBadRequest {
			t.Errorf("decision %s = %d %s", name, rr.Code, rr.Body.String())
		}
	}
	for name, query := range map[string]string{"no tenant": "", "default": "?tenantId=default", "bad status": "?tenantId=" + notifyTenant + "&status=active"} {
		if rr := e.do(http.MethodGet, suggestionsPath+query, ""); rr.Code != http.StatusBadRequest {
			t.Errorf("list %s = %d %s", name, rr.Code, rr.Body.String())
		}
	}
}

func TestV1LearningProtectedScopesAreRefusedWith403(t *testing.T) {
	e := newNotifyEnv(t, nil)
	e.setUpTaskify(t)
	// Taskify's own critical rules depend on payload values, so they do not block.
	e.suggest(t, suggestion("task.escalated", -5), http.StatusCreated)
	// A critical rule for every event of a type does.
	e.mustOK(t, http.MethodPost, "/v1/rules", `{"tenantId":"`+notifyTenant+`","name":"outage","attentionClass":"critical","matchAny":[{"eventTypes":["task.outage"]}]}`, http.StatusCreated)
	rr := e.do(http.MethodPost, suggestionsPath, suggestion("task.outage", -5))
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "critical and locked rules can never be adjusted by learning") {
		t.Fatalf("submit on a critical type = %d %s", rr.Code, rr.Body.String())
	}
	// The workspace's locked rules protect their scope too (the rig uses the built-in defaults).
	rr = e.do(http.MethodPost, suggestionsPath, strings.Replace(suggestion("security_advisory", -5), `"eventType"`, `"source":"github","eventType"`, 1))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("submit on a workspace locked rule = %d %s", rr.Code, rr.Body.String())
	}

	// A rule added after the suggestion blocks its approval, and nothing changes.
	s := e.suggest(t, suggestion("task.created", -5), http.StatusCreated)
	e.mustOK(t, http.MethodPost, "/v1/rules", `{"tenantId":"`+notifyTenant+`","name":"created","attentionClass":"critical","matchAny":[{"eventTypes":["task.created"]}]}`, http.StatusCreated)
	e.decide(t, notifyTenant, s.ID, "approve", http.StatusForbidden)
	if list := e.suggestions(t, "?tenantId="+notifyTenant+"&status=PENDING_APPROVAL"); len(list) != 2 {
		t.Fatalf("pending = %+v", list)
	}
}

func TestV1LearningAnotherTenantsOrAnUnknownIdIs404(t *testing.T) {
	e := newNotifyEnv(t, nil)
	s := e.suggest(t, suggestion("task.assigned", -5), http.StatusCreated)
	e.decide(t, "other_app", s.ID, "approve", http.StatusNotFound)
	e.decide(t, notifyTenant, "ta-000000000000000000000000", "approve", http.StatusNotFound)
	e.decide(t, notifyTenant, "0123456789abcdef", "approve", http.StatusNotFound) // a console-shaped id
	if list := e.suggestions(t, "?tenantId=other_app"); len(list) != 0 {
		t.Fatalf("another tenant sees %+v", list)
	}
	still := e.suggestions(t, "?tenantId="+notifyTenant)
	if len(still) != 1 || still[0].Status != "PENDING_APPROVAL" {
		t.Fatalf("another tenant's decision changed it: %+v", still)
	}
}

func TestV1LearningStaysApartFromTheConsole(t *testing.T) {
	e := newNotifyEnv(t, nil)
	s := e.suggest(t, suggestion("task.assigned", -5), http.StatusCreated)
	e.decide(t, notifyTenant, s.ID, "approve", http.StatusOK)

	rr := call(e.s, http.MethodGet, "/api/learning/adjustments", "", withKey)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), s.ID) || strings.Contains(rr.Body.String(), "task.assigned") {
		t.Fatalf("the console list shows an app row: %d %s", rr.Code, rr.Body.String())
	}
	var list adjustmentList
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || len(list.Adjustments) != 0 || list.Version != 0 {
		t.Fatalf("console adjustments = %+v %v", list, err)
	}
	if rr := call(e.s, http.MethodGet, "/api/learning/suggestions", "", withKey); rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), s.ID) {
		t.Fatalf("the console's suggestions show an app row: %d %s", rr.Code, rr.Body.String())
	}
	for _, action := range []string{"approve", "reject", "retire"} {
		if rr := call(e.s, http.MethodPost, "/api/learning/adjustments/"+s.ID+"/"+action, "", withKey); rr.Code != http.StatusNotFound {
			t.Errorf("the console %s of an app row = %d, want 404", action, rr.Code)
		}
	}
	// A console tuning run neither proposes for nor changes the app's row.
	if rr := call(e.s, http.MethodPost, "/api/learning/runs?wait=true", "", withKey); rr.Code != http.StatusOK {
		t.Fatalf("run = %d %s", rr.Code, rr.Body.String())
	}
	if got := e.suggestions(t, "?tenantId="+notifyTenant); len(got) != 1 || got[0].Status != "APPROVED" || got[0].Delta != -5 {
		t.Fatalf("after a console run = %+v", got)
	}
	// The console's own version never moves for an app decision.
	if v := e.s.tuner.Version(); v != 0 {
		t.Fatalf("console version = %d, want 0", v)
	}
}

func TestV1LearningDecisionsAreAuditedWithTheDeciderAndNoEvidenceText(t *testing.T) {
	e := newNotifyEnv(t, nil)
	s := e.suggest(t, suggestion("task.assigned", -5), http.StatusCreated)
	e.decide(t, notifyTenant, s.ID, "approve", http.StatusOK)
	e.decide(t, notifyTenant, s.ID, "retire", http.StatusOK)
	audit := call(e.s, http.MethodGet, "/api/audit", "", withKey).Body.String()
	for _, want := range []string{"tenant_learning.submit", "tenant_learning.approve", "tenant_learning.retire", "app:api-key", "decidedBy=Asha (admin)", s.ID} {
		if !strings.Contains(audit, want) {
			t.Errorf("audit lacks %q: %s", want, audit)
		}
	}
	if strings.Contains(audit, "dismiss these quickly") {
		t.Errorf("audit holds the app's rationale: %s", audit)
	}
}

func TestV1LearningShowsCountedEvidenceBesideTheClaim(t *testing.T) {
	e := newNotifyEnv(t, nil)
	e.setUpTaskify(t)
	n := e.notify(t, notifyBody("n1", "task.assigned", nil), http.StatusAccepted)
	for _, signal := range []string{"dismissed", "snoozed"} {
		body := `{"tenantId":"` + notifyTenant + `","userId":"u1","notificationId":"` + n.ID + `","signal":"` + signal + `"`
		if signal == "snoozed" {
			body += `,"snoozeDuration":"2h"`
		}
		e.mustOK(t, http.MethodPost, "/v1/feedback", body+`}`, http.StatusAccepted)
	}
	e.suggest(t, suggestion("task.assigned", -5), http.StatusCreated)
	got := e.suggestions(t, "?tenantId="+notifyTenant)
	if len(got) != 1 {
		t.Fatalf("list = %+v", got)
	}
	c := got[0].CountedEvidence
	if c.Signals != 2 || c.Negative != 1 || c.Snoozed != 1 || c.Positive != 0 || c.People != 1 || got[0].ClaimedEvidence.SignalCount != 40 {
		t.Fatalf("counted %+v claimed %+v: the two must be separate", c, got[0].ClaimedEvidence)
	}
}

func TestV1LearningRouteLabelAndLogsNeverHoldIdsOrText(t *testing.T) {
	for _, path := range []string{suggestionsPath, suggestionsPath + "/ta-0123/decision"} {
		if routeLabel(path) != "/v1/learning" || logPath(path) != "/v1/learning" {
			t.Fatalf("%s labelled %q / %q", path, routeLabel(path), logPath(path))
		}
	}
	e := newNotifyEnv(t, nil)
	s := e.suggest(t, suggestion("task.assigned", -5), http.StatusCreated)
	e.decide(t, notifyTenant, s.ID, "approve", http.StatusOK)
	e.suggestions(t, "?tenantId="+notifyTenant)
	metrics := call(e.s, http.MethodGet, "/metrics", "", withKey).Body.String()
	if !strings.Contains(metrics, `/v1/learning`) {
		t.Error("no /v1/learning series in the metrics")
	}
	for _, private := range []string{notifyTenant, s.ID, "dismiss these quickly", "Asha"} {
		if strings.Contains(metrics, private) || strings.Contains(e.logs.String(), private) {
			t.Errorf("%q reached the metrics or the logs", private)
		}
	}
}

func TestNoEvidenceCountsNothing(t *testing.T) {
	got, err := noEvidence{}.CountTenantSignals(context.Background(), "acme", time.Time{})
	if err != nil || len(got) != 0 {
		t.Fatalf("noEvidence = %+v %v", got, err)
	}
}
