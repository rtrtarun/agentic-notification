package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/dedup"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/preferences"
)

// TestCriticalEventsThatDifferOnlyByNULAreBothDelivered proves that the NUL strip
// can never make two critical events look like one. After the strip both events
// have the same dedup key, but each one is still delivered inline: no merge, no
// mute, no budget and no asynchronous hold.
func TestCriticalEventsThatDifferOnlyByNULAreBothDelivered(t *testing.T) {
	p, repo, _, provider := routedPipeline(standardToSlack)
	spy := &spyBudget{refuse: true}
	p.WithDeduper(dedup.NewMemoryDeduper(time.Minute)).
		WithPreferences(stubPrefs{preferences.Adjustment{AttentionClass: "background", Status: event.DecisionDigest, Reason: "muted"}}).
		WithBudget(spy).
		WithAsyncAttention()

	events := []event.Event{
		{ID: "sec-nul", Source: "git\x00hub", EventType: "security_advisory", Repository: "octo/repo"},
		{ID: "sec-clean", Source: "github", EventType: "security_advisory", Repository: "octo/repo"},
	}
	for _, evt := range events {
		res, err := p.Handle(context.Background(), evt)
		if err != nil {
			t.Fatalf("%s: %v", evt.ID, err)
		}
		if res.AttentionClass != event.AttentionCritical || res.DecisionState.Status != event.DecisionSent || res.MergedInto != "" {
			t.Fatalf("%s must be critical, sent and not merged: class %s, %+v, merged into %q",
				evt.ID, res.AttentionClass, res.DecisionState, res.MergedInto)
		}
	}

	if len(provider.sent) != 2 {
		t.Fatalf("both critical events must be delivered inline, got %d sends", len(provider.sent))
	}
	if spy.callCount() != 0 {
		t.Fatalf("the budget was consulted %d times for critical events", spy.callCount())
	}
	for _, evt := range events {
		got := stored(t, repo, evt.ID)
		if got.Source != "github" {
			t.Fatalf("%s: stored source %q, want the stripped %q", evt.ID, got.Source, "github")
		}
		if got.DecisionState.Status != event.DecisionSent || got.MergedInto != "" || got.AttentionPending {
			t.Fatalf("%s stored as %+v, merged into %q, pending %v", evt.ID, got.DecisionState, got.MergedInto, got.AttentionPending)
		}
	}
}
