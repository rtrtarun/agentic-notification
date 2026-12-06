package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/preferences"
)

// seedTenantEvent stores a tenant event the way POST /v1/notify will (40a-4c): through the event store.
func seedTenantEvent(t *testing.T, s *Server, id, tenantID, userID, taskID, class string, at time.Time) {
	t.Helper()
	err := s.eventRepo.Save(context.Background(), event.Event{
		ID: id, Source: "taskify", EventType: "task.assigned", AttentionClass: class,
		TenantID: tenantID, RecipientID: userID, CreatedAt: at,
		DecisionState: &event.DecisionState{Status: event.DecisionSent, Reason: "rule"},
		Payload:       map[string]any{"taskId": taskID},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func tenantFeedbackRows(t *testing.T, s *Server, tenantID string) []feedback.EventFeedback {
	t.Helper()
	rows, err := s.feedbackStore.(feedback.TenantStore).ListTenant(context.Background(), tenantID, feedback.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func feedbackServer(t *testing.T) *Server {
	t.Helper()
	s := newAuthServer(t, nil)
	now := time.Now().UTC()
	seedTenantEvent(t, s, "n-1", "acme", "u1", "T-1", event.AttentionStandard, now.Add(-time.Hour))
	seedTenantEvent(t, s, "n-2", "acme", "u1", "T-1", event.AttentionStandard, now.Add(-time.Minute))
	seedTenantEvent(t, s, "n-g", "globex", "u1", "T-1", event.AttentionStandard, now)
	return s
}

func TestTenantFeedbackAccepted(t *testing.T) {
	s := feedbackServer(t)
	for name, edit := range map[string]func(*http.Request){"bearer": withBearer, "x-api-key": withKey} {
		rr := call(s, http.MethodPost, v1FeedbackPath, `{"tenantId":"acme","userId":"u1","notificationId":"n-1","signal":"opened"}`, edit)
		if rr.Code != http.StatusAccepted || strings.TrimSpace(rr.Body.String()) != `{"status":"recorded"}` {
			t.Fatalf("%s: = %d %s", name, rr.Code, rr.Body.String())
		}
	}
	rr := call(s, http.MethodPost, v1FeedbackPath, `{"tenantId":"acme","userId":"u1","taskId":"T-1","signal":"snoozed","snoozeDuration":"2h","reason":"later"}`, withKey)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("by task = %d %s", rr.Code, rr.Body.String())
	}
	rr = call(s, http.MethodPost, v1FeedbackPath, `{"tenantId":"acme","userId":"u1","taskId":"T-unknown","signal":"dismissed"}`, withKey)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("unattributed = %d %s", rr.Code, rr.Body.String())
	}
	rows := tenantFeedbackRows(t, s, "acme")
	if len(rows) != 4 {
		t.Fatalf("rows = %+v", rows)
	}
	unattributed, snoozed := rows[0], rows[1]
	if unattributed.EventID != "" || unattributed.TaskID != "T-unknown" {
		t.Fatalf("unattributed = %+v", unattributed)
	}
	if snoozed.EventID != "n-2" || snoozed.SnoozeDuration != "2h" || snoozed.Action != "snoozed" || snoozed.Reason != "later" || snoozed.UserID != "u1" || snoozed.Source != "taskify" {
		t.Fatalf("snoozed = %+v", snoozed)
	}
	if len(tenantFeedbackRows(t, s, "globex")) != 0 {
		t.Fatal("another tenant gained rows")
	}
}

func TestTenantFeedbackIdempotentRepeat(t *testing.T) {
	s := feedbackServer(t)
	body := `{"tenantId":"acme","userId":"u1","notificationId":"n-1","signal":"opened","idempotencyKey":"fb-1"}`
	for i := 0; i < 3; i++ {
		if rr := call(s, http.MethodPost, v1FeedbackPath, body, withKey); rr.Code != http.StatusAccepted {
			t.Fatalf("attempt %d = %d %s", i, rr.Code, rr.Body.String())
		}
	}
	if n := len(tenantFeedbackRows(t, s, "acme")); n != 1 {
		t.Fatalf("rows = %d, want 1", n)
	}
}

func TestTenantFeedbackStatuses(t *testing.T) {
	s := feedbackServer(t)
	long := func(n int) string { return strings.Repeat("x", n) }
	cases := []struct {
		name   string
		body   string
		status int
		text   string
	}{
		{"invalid json", `{`, 400, "invalid request payload"},
		{"unknown key", `{"tenantId":"acme","userId":"u1","taskId":"T","signal":"opened","extra":1}`, 400, "unknown field"},
		{"missing tenant", `{"userId":"u1","taskId":"T","signal":"opened"}`, 400, "tenantId"},
		{"default tenant", `{"tenantId":"default","userId":"u1","taskId":"T","signal":"opened"}`, 400, "tenantId"},
		{"default, upper case", `{"tenantId":"DEFAULT","userId":"u1","taskId":"T","signal":"opened"}`, 400, "tenantId"},
		{"default, mixed case", `{"tenantId":"Default","userId":"u1","taskId":"T","signal":"opened"}`, 400, "tenantId"},
		{"bad user", `{"tenantId":"acme","userId":"a b","taskId":"T","signal":"opened"}`, 400, "userId"},
		{"no ids", `{"tenantId":"acme","userId":"u1","signal":"opened"}`, 400, "notificationId or taskId"},
		{"empty notification id and no task", `{"tenantId":"acme","userId":"u1","notificationId":"","signal":"opened"}`, 400, "notificationId or taskId"},
		{"unknown signal", `{"tenantId":"acme","userId":"u1","taskId":"T","signal":"liked"}`, 400, "signal"},
		{"snoozed without duration", `{"tenantId":"acme","userId":"u1","taskId":"T","signal":"snoozed"}`, 400, "snoozeDuration"},
		{"duration on opened", `{"tenantId":"acme","userId":"u1","taskId":"T","signal":"opened","snoozeDuration":"2h"}`, 400, "snoozeDuration"},
		{"bad duration", `{"tenantId":"acme","userId":"u1","taskId":"T","signal":"snoozed","snoozeDuration":"2 hours"}`, 400, "snoozeDuration"},
		{"task too long", `{"tenantId":"acme","userId":"u1","taskId":"` + long(129) + `","signal":"opened"}`, 400, "taskId"},
		{"reason too long", `{"tenantId":"acme","userId":"u1","taskId":"T","signal":"opened","reason":"` + long(1001) + `"}`, 400, "reason"},
		{"bad idempotency key", `{"tenantId":"acme","userId":"u1","taskId":"T","signal":"opened","idempotencyKey":"a\nb"}`, 400, "idempotencyKey"},
		{"unknown notification", `{"tenantId":"acme","userId":"u1","notificationId":"n-none","signal":"opened"}`, 404, "notification not found"},
		{"another tenant's notification", `{"tenantId":"acme","userId":"u1","notificationId":"n-g","signal":"opened"}`, 404, "notification not found"},
		{"another user's notification", `{"tenantId":"acme","userId":"u2","notificationId":"n-1","signal":"opened"}`, 404, "notification not found"},
	}
	for _, c := range cases {
		rr := call(s, http.MethodPost, v1FeedbackPath, c.body, withKey)
		if rr.Code != c.status || !strings.Contains(rr.Body.String(), c.text) {
			t.Errorf("%s = %d %s, want %d containing %q", c.name, rr.Code, rr.Body.String(), c.status, c.text)
		}
	}
	if n := len(tenantFeedbackRows(t, s, "acme")) + len(tenantFeedbackRows(t, s, "globex")); n != 0 {
		t.Fatalf("refused requests stored %d rows", n)
	}
	if len(tenantFeedbackRows(t, s, "default")) != 0 {
		t.Fatal("the default workspace gained tenant rows")
	}
}

func TestTenantFeedbackValidationDoesNotRepeatValues(t *testing.T) {
	s := feedbackServer(t)
	rr := call(s, http.MethodPost, v1FeedbackPath, `{"tenantId":"acme","userId":"u1","taskId":"T","signal":"super-secret-signal"}`, withKey)
	if rr.Code != http.StatusBadRequest || strings.Contains(rr.Body.String(), "super-secret-signal") {
		t.Fatalf("= %d %s", rr.Code, rr.Body.String())
	}
}

func TestTenantFeedbackAuthenticationAndMethods(t *testing.T) {
	s := newAuthServer(t, func(c *config.Config) { c.MaxBodyBytes = 256 })
	admin := signIn(t, s, adminEmail, adminPass)
	body := `{"tenantId":"acme","userId":"u1","taskId":"T","signal":"opened"}`
	for name, edit := range map[string]func(*http.Request){
		"no key":       nil,
		"wrong key":    func(r *http.Request) { r.Header.Set("X-API-Key", "wrong") },
		"wrong bearer": func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") },
		"session":      admin.apply(true),
	} {
		if rr := call(s, http.MethodPost, v1FeedbackPath, body, edit); rr.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401", name, rr.Code)
		}
	}
	if n := len(tenantFeedbackRows(t, s, "acme")); n != 0 {
		t.Fatalf("unauthenticated requests stored %d rows", n)
	}
	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		if rr := call(s, m, v1FeedbackPath, body, withKey); rr.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 405", m, rr.Code)
		}
	}
	big := `{"tenantId":"acme","userId":"u1","taskId":"T","signal":"opened","reason":"` + strings.Repeat("x", 300) + `"}`
	if rr := call(s, http.MethodPost, v1FeedbackPath, big, withKey); rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized = %d, want 413", rr.Code)
	}
}

func TestTenantFeedbackRouteLabel(t *testing.T) {
	for in, want := range map[string]string{v1FeedbackPath: v1FeedbackPath, v1FeedbackPath + "/x": v1FeedbackPath} {
		if got := routeLabel(in); got != want {
			t.Errorf("routeLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

type failingTenantFeedbackStore struct{ feedback.MemoryStore }

func (*failingTenantFeedbackStore) AddTenant(context.Context, string, feedback.EventFeedback) (bool, error) {
	return false, errors.New("store down")
}

func TestTenantFeedbackStoreFailureIs500AndLogsNothingPrivate(t *testing.T) {
	var logs strings.Builder
	s := feedbackServer(t)
	s.logger = captureLogger(&logs)
	s.tenantFeedback = feedback.NewTenantService(&failingTenantFeedbackStore{}, s.eventRepo.(feedback.TenantEvents))
	body := `{"tenantId":"acme-co","userId":"person.secret","taskId":"T-secret","signal":"dismissed","reason":"private words","idempotencyKey":"key-secret"}`
	rr := call(s, http.MethodPost, v1FeedbackPath, body, withKey)
	if rr.Code != http.StatusInternalServerError || strings.Contains(rr.Body.String(), "store down") {
		t.Fatalf("= %d %s, want 500 without the cause", rr.Code, rr.Body.String())
	}
	// A refused request is not logged with its values either.
	call(s, http.MethodPost, v1FeedbackPath, `{"tenantId":"acme-co","userId":"person.secret","signal":"private-signal","taskId":"T-secret"}`, withKey)
	out := logs.String()
	if !strings.Contains(out, "tenant feedback request failed") {
		t.Fatalf("the failure must be logged:\n%s", out)
	}
	for _, private := range []string{"person.secret", "T-secret", "private words", "key-secret", "private-signal", "acme-co"} {
		if strings.Contains(out, private) {
			t.Fatalf("%q reached the logs:\n%s", private, out)
		}
	}
}

// Tenant signals never reach what the console and the learning layers read.
func TestTenantFeedbackNeverFeedsConsoleOrLearning(t *testing.T) {
	s := feedbackServer(t)
	ctx := context.Background()
	for i := 0; i < s.learning.MinSignals()+5; i++ {
		body := `{"tenantId":"acme","userId":"u1","notificationId":"n-1","signal":"dismissed"}`
		if rr := call(s, http.MethodPost, v1FeedbackPath, body, withKey); rr.Code != http.StatusAccepted {
			t.Fatalf("post %d = %d", i, rr.Code)
		}
	}
	if n := len(tenantFeedbackRows(t, s, "acme")); n < s.learning.MinSignals() {
		t.Fatalf("only %d tenant rows stored", n)
	}
	// What learning and the tuner read.
	if got, err := s.feedbackStore.List(ctx, feedback.Filter{}); err != nil || len(got) != 0 {
		t.Fatalf("console store List = %+v, %v; want none", got, err)
	}
	if got, err := s.feedbackStore.List(ctx, feedback.Filter{EventID: "n-1", UserID: "u1"}); err != nil || len(got) != 0 {
		t.Fatalf("console store List by event = %+v, %v; want none", got, err)
	}
	if err := s.learning.Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := s.learning.Review(ctx); err != nil || len(got) != 0 {
		t.Fatalf("learning suggestions = %+v, %v; want none", got, err)
	}
	// And the console endpoints answer without tenant rows.
	rr := call(s, http.MethodGet, "/api/learning/suggestions", "", withKey)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "n-1") {
		t.Fatalf("suggestions = %d %s", rr.Code, rr.Body.String())
	}
}

// Feedback on a critical notification, muted included, is stored as a signal and changes nothing:
// no override, no preference, no change to the event.
func TestTenantFeedbackOnCriticalEventChangesNothing(t *testing.T) {
	s := newAuthServer(t, nil)
	ctx := context.Background()
	seedTenantEvent(t, s, "n-crit", "acme", "u1", "T-C", event.AttentionCritical, time.Now().UTC())
	for _, sig := range []string{"muted", "dismissed", "opened", "acted"} {
		body := `{"tenantId":"acme","userId":"u1","notificationId":"n-crit","signal":"` + sig + `"}`
		if rr := call(s, http.MethodPost, v1FeedbackPath, body, withKey); rr.Code != http.StatusAccepted {
			t.Fatalf("%s = %d", sig, rr.Code)
		}
	}
	if rr := call(s, http.MethodPost, v1FeedbackPath, `{"tenantId":"acme","userId":"u1","taskId":"T-C","signal":"snoozed","snoozeDuration":"1d"}`, withKey); rr.Code != http.StatusAccepted {
		t.Fatalf("snoozed = %d", rr.Code)
	}
	if n := len(tenantFeedbackRows(t, s, "acme")); n != 5 {
		t.Fatalf("stored %d signals, want 5", n)
	}
	if list := s.overrides.List(); len(list) != 0 {
		t.Fatalf("overrides were created: %+v", list)
	}
	if _, err := s.tenantPreferences.Get(ctx, "acme", "u1"); !errors.Is(err, preferences.ErrTenantNotFound) {
		t.Fatalf("a preference exists after feedback: %v", err)
	}
	evt, ok, err := s.eventRepo.(feedback.TenantEvents).GetForRecipient(ctx, "acme", "u1", "n-crit")
	if err != nil || !ok || evt.AttentionClass != event.AttentionCritical || evt.DecisionState.Status != event.DecisionSent {
		t.Fatalf("the critical event changed: %+v %v %v", evt, ok, err)
	}
	// The person's routing decision for a critical event stays "no adjustment", whatever was signalled.
	if _, applied, err := s.tenantPreferences.DecideFor(ctx, "acme", "u1", evt); err != nil || applied {
		t.Fatalf("DecideFor adjusted a critical event: applied=%v err=%v", applied, err)
	}
}
