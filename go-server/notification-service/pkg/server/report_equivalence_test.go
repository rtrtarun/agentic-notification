package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/integrations"
	"github.com/agentpulse/notification-service/pkg/traces"
)

// seedReports saves events with equal times, mixed-case run ids and types, every decision
// status, and some critical and merged events.
func seedReports(t *testing.T, repo event.Repository) {
	t.Helper()
	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	statuses := []string{event.DecisionSent, event.DecisionDigest, event.DecisionDelayed, event.DecisionBudgetExceeded, event.DecisionQueued}
	classes := []string{event.AttentionStandard, event.AttentionBackground, event.AttentionCritical}
	for i := 0; i < equivalenceEvents; i++ {
		e := event.Event{
			ID: fmt.Sprintf("%c-%d", "aAz_"[i%4], i), Source: []string{"github", "agent"}[i%7%2],
			EventType: fmt.Sprintf("%c%d", "tT"[i%2], i%11), AttentionClass: classes[i%3],
			DecisionState: &event.DecisionState{Status: statuses[i%5]},
			CreatedAt:     base.Add(time.Duration((i*37)%90) * time.Second), Payload: map[string]any{},
		}
		if i%3 != 0 {
			e.TraceID = fmt.Sprintf("%c-run%d", "rR"[i%2], i%23)
		}
		if i%13 == 0 {
			e.MergedInto = "a-0"
		}
		if err := repo.Save(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
}

// assertReportsMatchTheOldAlgorithm compares each new read with what milestone 43b and before
// computed from the newest events in Go.
func assertReportsMatchTheOldAlgorithm(t *testing.T, s *Server) {
	t.Helper()
	ctx := context.Background()
	all, err := eventtest.All(ctx, s.eventRepo)
	if err != nil {
		t.Fatal(err)
	}

	old := traces.Group(all)
	for _, limit := range []int{1, 7, maxTracesLimit} {
		want := []traces.Summary{}
		for _, tr := range old[:min(limit, len(old))] {
			want = append(want, tr.Summary)
		}
		assertSameJSON(t, s, fmt.Sprintf("/api/traces?limit=%d", limit), map[string]any{"traces": want})
	}
	for _, tr := range old {
		assertSameJSON(t, s, "/api/traces/"+tr.TraceID, tr)
	}

	var held []string
	for _, e := range all {
		status := e.DecisionState.Status
		if e.AttentionClass != event.AttentionCritical && e.MergedInto == "" &&
			(status == event.DecisionDigest || status == event.DecisionDelayed || status == event.DecisionBudgetExceeded) {
			held = append(held, e.ID)
		}
	}
	got, err := s.eventRepo.Held(ctx, event.HeldCursor{}, time.Now(), maxEventsLimit)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range got {
		ids = append(ids, e.ID)
	}
	sort.Strings(held)
	sort.Strings(ids)
	if len(held) == 0 || !slices.Equal(ids, held) {
		t.Fatalf("Held = %v\nwant %v", ids, held)
	}

	assertSameJSON(t, s, "/api/integrations", map[string]any{"integrations": []integrations.Integration{
		integrations.GitHub(integrations.GitHubSettings{
			SecretConfigured: s.cfg.GitHubWebhookSecret != "", AllowUnsigned: s.cfg.AllowUnsignedWebhooks,
		}, oldSummary(all)),
	}})
}

// oldSummary is the count the integrations page made in Go over the newest events.
func oldSummary(events []event.Event) event.SourceSummary {
	var out event.SourceSummary
	counts := map[string]int{}
	for _, e := range events {
		if e.Source != "github" {
			continue
		}
		out.Total++
		counts[e.EventType]++
		if out.LastAt == nil || e.CreatedAt.After(*out.LastAt) {
			at := e.CreatedAt
			out.LastAt, out.LastType = &at, e.EventType
		}
	}
	for eventType, n := range counts {
		out.Top = append(out.Top, event.TypeCount{EventType: eventType, Count: n})
	}
	sort.Slice(out.Top, func(i, j int) bool {
		if out.Top[i].Count != out.Top[j].Count {
			return out.Top[i].Count > out.Top[j].Count
		}
		return out.Top[i].EventType < out.Top[j].EventType
	})
	out.Top = out.Top[:min(integrations.MaxEventTypes, len(out.Top))]
	return out
}

func assertSameJSON(t *testing.T, s *Server, path string, want any) {
	t.Helper()
	rr := inboxCall(s, http.MethodGet, path, "")
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if err := json.Unmarshal(rr.Body.Bytes(), &a); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(wantJSON, &b); err != nil {
		t.Fatal(err)
	}
	gotJSON, _ := json.Marshal(a)
	wantJSON, _ = json.Marshal(b)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("GET %s\n got %s\nwant %s", path, gotJSON, wantJSON)
	}
}

func TestReportsEqualTheOldAlgorithm(t *testing.T) {
	s, repo := newEventsServer(t, 0)
	seedReports(t, repo)
	assertReportsMatchTheOldAlgorithm(t, s)
}

// A critical event is sent as before and is never part of a digest, even beside held events.
func TestACriticalEventIsSentAndNeverDigested(t *testing.T) {
	s := newDeliveryServer(t, nil)
	rr := inboxCall(s, http.MethodPost, "/api/events",
		`{"id":"crit-1","agent":{"name":"bot"},"title":"outage","source":"github","eventType":"security_advisory"}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("post = %d %s", rr.Code, rr.Body.String())
	}
	sent, err := s.eventRepo.Get(context.Background(), "crit-1")
	if err != nil {
		t.Fatal(err)
	}
	if sent.AttentionClass != event.AttentionCritical || sent.DecisionState.Status != event.DecisionSent {
		t.Fatalf("critical event = %s %s", sent.AttentionClass, sent.DecisionState.Status)
	}
	if err := s.eventRepo.Save(context.Background(), event.Event{
		ID: "held-1", Source: "github", EventType: "star", AttentionClass: event.AttentionBackground,
		DecisionState: &event.DecisionState{Status: event.DecisionDigest}, Payload: map[string]any{},
	}); err != nil {
		t.Fatal(err)
	}
	digest := inboxCall(s, http.MethodPost, "/api/digests/generate", "")
	if digest.Code != http.StatusCreated || strings.Contains(digest.Body.String(), "crit-1") ||
		!strings.Contains(digest.Body.String(), "held-1") {
		t.Fatalf("digest = %d %s", digest.Code, digest.Body.String())
	}
}

func TestReportReadFailuresAnswer500(t *testing.T) {
	s, _ := newEventsServer(t, 0)
	s.eventRepo = failingRepo{err: errors.New("db down")}
	for _, path := range []string{"/api/traces", "/api/traces/run-1", "/api/integrations"} {
		rr := inboxCall(s, http.MethodGet, path, "")
		if rr.Code != http.StatusInternalServerError || strings.Contains(rr.Body.String(), "db down") {
			t.Errorf("GET %s = %d %s", path, rr.Code, rr.Body.String())
		}
	}
}
