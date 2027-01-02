package server

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"net/http"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pagination"
)

const equivalenceEvents = 300

// seedEquivalence saves events with many equal times and mixed-case ids, some in a trace.
func seedEquivalence(t *testing.T, repo event.Repository) {
	t.Helper()
	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < equivalenceEvents; i++ {
		e := event.Event{
			ID: fmt.Sprintf("%c-%d", "aAz_"[i%4], i), Source: "github", EventType: "star", AttentionClass: event.AttentionBackground,
			CreatedAt: base.Add(time.Duration((i*37)%90) * time.Second), Payload: map[string]any{},
		}
		if i%3 == 0 {
			e.TraceID = "run"
		}
		if err := repo.Save(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
}

// oldPages is what GET /events answered before milestone 43b: every page of the recent events,
// sorted and filtered in Go.
func oldPages(t *testing.T, repo event.Repository, traceID string, limit int) [][]string {
	t.Helper()
	all, err := eventtest.All(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	sort.SliceStable(all, func(i, j int) bool {
		return pagination.Newer(all[i].CreatedAt, all[i].ID, all[j].CreatedAt, all[j].ID)
	})
	var matching []string
	for _, e := range all {
		if traceID == "" || e.TraceID == traceID {
			matching = append(matching, e.ID)
		}
	}
	var pages [][]string
	for len(matching) > limit {
		pages, matching = append(pages, matching[:limit]), matching[limit:]
	}
	return append(pages, matching)
}

// walkEvents follows nextCursor from the first page of GET /events to the last.
func walkEvents(t *testing.T, s *Server, traceID string, limit int) [][]string {
	t.Helper()
	var pages [][]string
	cursor := ""
	for {
		rr := getEvents(s, fmt.Sprintf("?limit=%d&traceId=%s&cursor=%s", limit, traceID, cursor), true)
		var body struct {
			Events []struct {
				ID string `json:"id"`
			} `json:"events"`
			NextCursor string `json:"nextCursor"`
		}
		if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &body) != nil {
			t.Fatalf("GET /events = %d %s", rr.Code, rr.Body.String())
		}
		var ids []string
		for _, e := range body.Events {
			ids = append(ids, e.ID)
		}
		pages = append(pages, ids)
		if body.NextCursor == "" {
			return pages
		}
		if len(pages) > 2000 {
			t.Fatal("the cursors never end")
		}
		cursor = body.NextCursor
	}
}

func assertPagesMatchTheOldAlgorithm(t *testing.T, s *Server) {
	t.Helper()
	for _, traceID := range []string{"", "run", "none"} {
		for _, limit := range []int{1, 7, 100, equivalenceEvents, maxEventsLimit} {
			got, want := walkEvents(t, s, traceID, limit), oldPages(t, s.eventRepo, traceID, limit)
			if !slices.EqualFunc(got, want, slices.Equal[[]string]) {
				t.Fatalf("trace %q, limit %d:\n got %v\nwant %v", traceID, limit, got, want)
			}
		}
	}
}

func TestEventPagesEqualTheOldAlgorithm(t *testing.T) {
	s, repo := newEventsServer(t, 0)
	seedEquivalence(t, repo)
	assertPagesMatchTheOldAlgorithm(t, s)
}
