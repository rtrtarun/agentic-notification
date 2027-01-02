package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/event"
)

// oldCriticalEvent sends a critical event and then buries it behind event.DefaultListLimit newer
// ones, so that only a lookup by id finds it (milestone 43b).
func oldCriticalEvent(t *testing.T, s *Server) string {
	t.Helper()
	rr := webhook(s, "security_advisory", "s1", securityPayload)
	if !strings.Contains(rr.Body.String(), `"attentionClass":"critical"`) {
		t.Fatalf("the event must be critical: %s", rr.Body.String())
	}
	id := eventID(t, rr)
	ctx := context.Background()
	for i := 0; i < event.DefaultListLimit; i++ {
		if err := s.eventRepo.Save(ctx, event.Event{ID: fmt.Sprintf("newer-%d", i), Source: "github", EventType: "star"}); err != nil {
			t.Fatal(err)
		}
	}
	recent, _, err := s.eventRepo.Page(ctx, event.PageQuery{Limit: event.DefaultListLimit})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range recent {
		if e.ID == id {
			t.Fatal("the critical event must be outside the recent window")
		}
	}
	return id
}

func TestExplainOfAnOldCriticalEventNeverReachesTheModel(t *testing.T) {
	model := newFakeOllama(t)
	s := newAuthServer(t, withOllama(model))
	id := oldCriticalEvent(t, s)
	before := model.calls.Load()

	rr := call(s, http.MethodGet, "/api/explain/"+id, "", withKey)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"model":"`+attention.ModelHeuristic+`"`) {
		t.Fatalf("explain = %d %s", rr.Code, rr.Body.String())
	}
	got, err := (mcpBackend{s}).Explain(context.Background(), id)
	if err != nil {
		t.Fatalf("explain_decision: %v", err)
	}
	if answer, ok := got.(map[string]string); !ok || answer["model"] != attention.ModelHeuristic {
		t.Fatalf("explain_decision = %v", got)
	}
	if calls := model.calls.Load(); before != 0 || calls != 0 {
		t.Fatalf("the model was called %d times for a critical event", calls)
	}
}

func TestNeverFeedbackOnAnOldCriticalEventIsRefused(t *testing.T) {
	s := newAuthServer(t, nil)
	id := oldCriticalEvent(t, s)

	rr := sendFeedback(s, withKey, `{"eventId":"`+id+`","action":"never"}`)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "critical events cannot be muted") {
		t.Fatalf("never on an old critical event = %d %s, want 400", rr.Code, rr.Body.String())
	}
	if got := s.overrides.List(); len(got) != 0 {
		t.Fatalf("no override may be made: %+v", got)
	}
}
