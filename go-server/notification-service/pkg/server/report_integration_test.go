//go:build integration

package server

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/integrations"
	"github.com/agentpulse/notification-service/pkg/traces"
)

func TestReportsEqualTheOldAlgorithmOnPostgreSQL(t *testing.T) {
	s, _ := newPostgresEventsServer(t)
	seedReports(t, s.eventRepo)
	assertReportsMatchTheOldAlgorithm(t, s)
}

// Runs, held events and GitHub events older than the newest 1000 are read (milestone 43c), and
// a critical row that claims to be held never reaches a digest.
func TestOldEventsReachTracesDigestsAndIntegrationsOnPostgreSQL(t *testing.T) {
	s, conn := newPostgresEventsServer(t)
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO events (id, source, event_type, attention_class, decision_status, trace_id, created_at) VALUES
		 ('old-step', 'github', 'push', 'standard', 'sent', 'long-run', TIMESTAMPTZ '2026-01-01'),
		 ('old-held', 'github', 'star', 'background', 'digest', NULL, TIMESTAMPTZ '2026-01-01'),
		 ('old-crit', 'github', 'alert', 'critical', 'digest', NULL, TIMESTAMPTZ '2026-01-01')`,
		`INSERT INTO events (id, source, event_type, attention_class, decision_status, created_at)
		 SELECT 'f' || i, 'github', 'ping', 'standard', 'sent', TIMESTAMPTZ '2026-02-01' + i * interval '1 second'
		 FROM generate_series(1, 1500) AS i`,
		`INSERT INTO events (id, source, event_type, attention_class, decision_status, trace_id, created_at) VALUES
		 ('new-step', 'agent', 'agent.complete', 'standard', 'sent', 'long-run', TIMESTAMPTZ '2026-03-01')`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	trace := decode[traces.Trace](t, inboxCall(s, http.MethodGet, "/api/traces/long-run", ""))
	var steps []string
	for _, step := range trace.StepList {
		steps = append(steps, step.EventID)
	}
	if !slices.Equal(steps, []string{"old-step", "new-step"}) {
		t.Fatalf("steps = %v", steps)
	}
	list := decode[struct{ Traces []traces.Summary }](t, inboxCall(s, http.MethodGet, "/api/traces", ""))
	if len(list.Traces) != 1 || list.Traces[0].Steps != 2 {
		t.Fatalf("traces = %+v", list.Traces)
	}

	got := decode[struct{ Integrations []integrations.Integration }](t, inboxCall(s, http.MethodGet, "/api/integrations", ""))
	if len(got.Integrations) != 1 || got.Integrations[0].EventsReceived != 1503 {
		t.Fatalf("integrations = %+v", got.Integrations)
	}

	digest := inboxCall(s, http.MethodPost, "/api/digests/generate", "")
	if body := digest.Body.String(); digest.Code != http.StatusCreated || !strings.Contains(body, "old-held") ||
		strings.Contains(body, "old-crit") || !strings.Contains(body, `"count":1`) {
		t.Fatalf("digest = %d %s", digest.Code, digest.Body.String())
	}
}
