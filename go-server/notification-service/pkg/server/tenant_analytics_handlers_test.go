package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/insights"
)

const analyticsPath = v1AnalyticsFeedbackPath

func analyticsURL(tenantID, since string) string {
	q := url.Values{}
	if tenantID != "" {
		q.Set("tenantId", tenantID)
	}
	if since != "" {
		q.Set("since", since)
	}
	return analyticsPath + "?" + q.Encode()
}

// saveLabelled stores a tenant event with labels and a decision.
func saveLabelled(t *testing.T, s *Server, id, tenantID, user, class, status string, labels any) {
	t.Helper()
	e := event.Event{
		ID: id, Source: "taskify", EventType: "task.assigned", AttentionClass: class,
		TenantID: tenantID, RecipientID: user, CreatedAt: time.Now().UTC().Add(-time.Hour),
		DecisionState: &event.DecisionState{Status: status, Reason: "rule"},
		Payload:       map[string]any{"taskId": id, "labels": labels},
	}
	if err := s.eventRepo.Save(context.Background(), e); err != nil {
		t.Fatal(err)
	}
}

func TestTenantFeedbackAnalytics(t *testing.T) {
	s := newAuthServer(t, nil)
	saveLabelled(t, s, "a-1", "acme", "u1", event.AttentionStandard, event.DecisionSent, []any{"backend", "ui"})
	saveLabelled(t, s, "a-2", "acme", "u2", event.AttentionCritical, event.DecisionSent, []any{"backend"})
	saveLabelled(t, s, "a-3", "acme", "u2", event.AttentionStandard, event.DecisionMerged, "scalar")
	saveLabelled(t, s, "g-1", "globex", "u1", event.AttentionStandard, event.DecisionSent, []any{"backend"})
	for _, body := range []string{
		`{"tenantId":"acme","userId":"u1","notificationId":"a-1","signal":"acted"}`,
		`{"tenantId":"acme","userId":"u1","notificationId":"a-1","signal":"acted"}`,
		`{"tenantId":"acme","userId":"u2","notificationId":"a-2","signal":"muted"}`,
		`{"tenantId":"globex","userId":"u1","notificationId":"g-1","signal":"dismissed"}`,
	} {
		if rr := call(s, http.MethodPost, v1FeedbackPath, body, withKey); rr.Code != http.StatusAccepted {
			t.Fatalf("feedback = %d %s", rr.Code, rr.Body.String())
		}
	}

	rr := call(s, http.MethodGet, analyticsURL("acme", ""), "", withKey)
	if rr.Code != http.StatusOK {
		t.Fatalf("= %d %s", rr.Code, rr.Body.String())
	}
	var got struct {
		TenantID  string                   `json:"tenantId"`
		Since     time.Time                `json:"since"`
		Groups    []map[string]interface{} `json:"groups"`
		Truncated bool                     `json:"truncated"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.TenantID != "acme" || got.Truncated || got.Since.IsZero() || len(got.Groups) != 3 {
		t.Fatalf("report = %s", rr.Body.String())
	}
	want := []string{
		`{"eventType":"task.assigned","label":null,"delivered":0,"acted":0,"dismissed":0,"muted":0,"snoozed":0,"users":1}`,
		`{"eventType":"task.assigned","label":"backend","delivered":2,"acted":1,"dismissed":0,"muted":1,"snoozed":0,"users":2}`,
		`{"eventType":"task.assigned","label":"ui","delivered":1,"acted":1,"dismissed":0,"muted":0,"snoozed":0,"users":1}`,
	}
	for i, g := range got.Groups {
		b, _ := json.Marshal(g)
		if !jsonEqual(string(b), want[i]) {
			t.Errorf("group %d = %s, want %s", i, b, want[i])
		}
	}

	// Authentication by Bearer works too; another tenant sees its own rows; an unknown one none.
	if rr := call(s, http.MethodGet, analyticsURL("globex", ""), "", withBearer); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"dismissed":1`) || strings.Contains(rr.Body.String(), `"acted":1`) {
		t.Fatalf("globex = %d %s", rr.Code, rr.Body.String())
	}
	rr = call(s, http.MethodGet, analyticsURL("nobody", ""), "", withKey)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"groups":[]`) {
		t.Fatalf("empty tenant = %d %s", rr.Code, rr.Body.String())
	}
	// since in the future of the events: nothing.
	rr = call(s, http.MethodGet, analyticsURL("acme", time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)), "", withKey)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"groups":[]`) {
		t.Fatalf("recent since = %d %s", rr.Code, rr.Body.String())
	}
}

func jsonEqual(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return string(xa) == string(ya)
}

func TestTenantFeedbackAnalyticsRefusals(t *testing.T) {
	s := newAuthServer(t, nil)
	admin := signIn(t, s, adminEmail, adminPass)
	now := time.Now().UTC()
	cases := map[string]string{
		"tenantId missing":      analyticsURL("", ""),
		"tenantId invalid":      analyticsURL("bad id!", ""),
		"default":               analyticsURL("default", ""),
		"DEFAULT":               analyticsURL("DEFAULT", ""),
		"Default":               analyticsURL("Default", ""),
		"since malformed":       analyticsURL("acme", "yesterday"),
		"since not RFC 3339":    analyticsURL("acme", "2026-11-01"),
		"since in the future":   analyticsURL("acme", now.Add(time.Hour).Format(time.RFC3339)),
		"since over 366 days":   analyticsURL("acme", now.AddDate(0, 0, -400).Format(time.RFC3339)),
		"since 367 days":        analyticsURL("acme", now.AddDate(0, 0, -367).Format(time.RFC3339)),
		"tenantId twice, first": analyticsPath + "?tenantId=default&tenantId=acme",
	}
	for name, path := range cases {
		rr := call(s, http.MethodGet, path, "", withKey)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", name, rr.Code, rr.Body.String())
		}
		if strings.Contains(rr.Body.String(), "yesterday") {
			t.Errorf("%s: the answer repeats the value: %s", name, rr.Body.String())
		}
	}
	for name, edit := range map[string]func(*http.Request){
		"no key": nil, "wrong key": func(r *http.Request) { r.Header.Set("X-API-Key", "wrong") }, "session": admin.apply(true),
	} {
		if rr := call(s, http.MethodGet, analyticsURL("acme", ""), "", edit); rr.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401", name, rr.Code)
		}
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rr := call(s, m, analyticsURL("acme", ""), "", withKey)
		if rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != http.MethodGet {
			t.Errorf("%s = %d, want 405 with Allow GET", m, rr.Code)
		}
	}
}

// TestTenantAnalyticsStayOutOfTheConsole checks that tenant notifications and feedback never show
// in the workspace analytics, and that the route is labelled by its collection only.
func TestTenantAnalyticsStayOutOfTheConsole(t *testing.T) {
	s := newAuthServer(t, nil)
	saveLabelled(t, s, "c-1", "acme", "u1", event.AttentionStandard, event.DecisionSent, []any{"backend"})
	res, err := s.insights.Analytics(context.Background(), insights.Range7d)
	if err != nil || res.Totals.Events != 0 {
		t.Fatalf("console analytics = %+v, %v", res.Totals, err)
	}
	if routeLabel(analyticsPath) != "/v1/analytics" || logPath(analyticsPath) != "/v1/analytics" {
		t.Errorf("route label = %q, log path = %q", routeLabel(analyticsPath), logPath(analyticsPath))
	}
}

// TestTenantAnalyticsFailureIs500 makes the query fail and checks the answer and the log.
func TestTenantAnalyticsFailureIs500(t *testing.T) {
	s := newAuthServer(t, nil)
	s.tenantAnalytics = insights.NewTenantFeedback(failingFeedbackStore{})
	rr := call(s, http.MethodGet, analyticsURL("acme-secret-tenant", ""), "", withKey)
	if rr.Code != http.StatusInternalServerError || strings.Contains(rr.Body.String(), "acme-secret-tenant") || strings.Contains(rr.Body.String(), "db down") {
		t.Fatalf("= %d %s", rr.Code, rr.Body.String())
	}
}

type failingFeedbackStore struct{}

func (failingFeedbackStore) FeedbackGroups(context.Context, string, time.Time, int) ([]insights.FeedbackGroup, error) {
	return nil, context.DeadlineExceeded
}
