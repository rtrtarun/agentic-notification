//go:build integration

package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
	"github.com/agentpulse/notification-service/pkg/learning"
)

func newPostgresEventsServer(t *testing.T) (*Server, *sql.DB) {
	t.Helper()
	conn, url := dbtest.OpenIsolatedURL(t)
	return newNotifyEnv(t, func(c *config.Config) { c.DatabaseURL = url }).s, conn
}

func TestEventPagesEqualTheOldAlgorithmOnPostgreSQL(t *testing.T) {
	s, _ := newPostgresEventsServer(t)
	seedEquivalence(t, s.eventRepo)
	assertPagesMatchTheOldAlgorithm(t, s)
}

// Events older than the newest 1000 are reachable by cursor, explanation, MCP and feedback, and
// learning counts that feedback (milestone 43b).
func TestOldEventsAreReachableOnPostgreSQL(t *testing.T) {
	s, conn := newPostgresEventsServer(t)
	ctx := context.Background()
	const total = 1500
	// e0001 to e0003 are the oldest and form one run.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO events (id, source, event_type, attention_class, decision_status, trace_id, created_at)
		SELECT 'e' || lpad(i::text, 4, '0'), 'github', 'star', 'standard', 'queued',
		       CASE WHEN i <= 3 THEN 'old-run' END, TIMESTAMPTZ '2026-01-01' + i * interval '1 second'
		FROM generate_series(1, $1::int) AS i`, total); err != nil {
		t.Fatal(err)
	}
	if recent, _, err := s.eventRepo.Page(ctx, event.PageQuery{Limit: event.DefaultListLimit}); err != nil || len(recent) != event.DefaultListLimit || recent[len(recent)-1].ID != "e0501" {
		t.Fatalf("the window must leave e0001 out: %d, %v", len(recent), err)
	}

	var walked []string
	for _, page := range walkEvents(t, s, "", maxEventsLimit) {
		walked = append(walked, page...)
	}
	if len(walked) != total || walked[0] != "e1500" || walked[total-1] != "e0001" {
		t.Fatalf("the cursors reached %d events", len(walked))
	}

	call := func(method, path, body string) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, apiRequest(method, path, body))
		return rr
	}
	if rr := call(http.MethodGet, "/api/explain/e0001", ""); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"eventId":"e0001"`) {
		t.Fatalf("explain = %d %s", rr.Code, rr.Body.String())
	}
	backend := mcpBackend{s}
	if _, err := backend.Explain(ctx, "e0001"); err != nil {
		t.Fatalf("explain_decision: %v", err)
	}
	got, err := backend.RecentEvents(ctx, "old-run", 20)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	for i := 1; i <= 3; i++ {
		if !strings.Contains(string(raw), fmt.Sprintf(`"id":"e%04d"`, i)) {
			t.Fatalf("get_recent_events of the old run = %s", raw)
		}
	}

	for i := 0; i < learning.DefaultMinSignals; i++ {
		body := fmt.Sprintf(`{"eventId":"e0001","action":%q}`, feedback.ActionDismissed)
		if rr := call(http.MethodPost, "/feedback", body); rr.Code >= http.StatusMultipleChoices {
			t.Fatalf("feedback = %d %s", rr.Code, rr.Body.String())
		}
	}
	rr := call(http.MethodGet, learningPrefix, "")
	want := fmt.Sprintf(`"dismissed":%d`, learning.DefaultMinSignals)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), want) {
		t.Fatalf("suggestions = %d %s", rr.Code, rr.Body.String())
	}
}
