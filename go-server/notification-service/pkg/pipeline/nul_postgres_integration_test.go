//go:build integration

package pipeline

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// TestPostgresStoresACriticalEventThatCarriedNULCharacters proves what the stripping is for:
// PostgreSQL refuses U+0000, so without it this event could never be saved.
func TestPostgresStoresACriticalEventThatCarriedNULCharacters(t *testing.T) {
	conn := dbtest.Open(t)
	repo := event.NewPostgresRepository(conn)
	provider := &recordingProvider{}
	p := New(policy.NewEngine([]policy.Rule{{
		Name: "outage",
		When: policy.RuleCondition{Source: "nul"},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "outage"},
	}}), delivery.NewService(provider), repo, Config{DefaultEmailRecipients: []string{"ops@example.com"}})
	ctx := context.Background()
	id := fmt.Sprintf("nul-%d", time.Now().UnixNano())

	_, err := p.Handle(ctx, event.Event{
		ID: id, Source: "n\x00ul", EventType: "al\x00arm", Repository: "acme/\x00api", AgentName: "o\x00ps",
		Title: "t\x00", Body: "b\x00",
		Payload: map[string]any{"ti\x00tle": "do\x00wn", "list": []any{map[string]any{"k\x00": "v\x00"}}},
	})
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(provider.sent) != 1 {
		t.Fatalf("want one inline delivery, got %d", len(provider.sent))
	}
	if found, err := repo.Exists(ctx, id); err != nil || !found {
		t.Fatalf("the event was not stored: %v %v", found, err)
	}
}
