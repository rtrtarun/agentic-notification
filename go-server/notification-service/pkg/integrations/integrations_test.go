package integrations_test

import (
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/integrations"
)

func TestStatusFollowsTheWebhookAuthRules(t *testing.T) {
	cases := []struct {
		name string
		in   integrations.GitHubSettings
		want string
	}{
		{"secret set", integrations.GitHubSettings{SecretConfigured: true}, integrations.StatusReady},
		{"secret wins over unsigned", integrations.GitHubSettings{SecretConfigured: true, AllowUnsigned: true}, integrations.StatusReady},
		{"unsigned allowed", integrations.GitHubSettings{AllowUnsigned: true}, integrations.StatusUnsigned},
		{"nothing set fails closed", integrations.GitHubSettings{}, integrations.StatusBlocked},
	}
	for _, c := range cases {
		if got := integrations.GitHub(c.in, event.SourceSummary{}); got.Status != c.want || got.Signing == "" || got.WebhookPath != "/webhooks/github" {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

func TestReportsTheStoredSummary(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	got := integrations.GitHub(integrations.GitHubSettings{SecretConfigured: true}, event.SourceSummary{
		Total: 3, LastAt: &at, LastType: "issues",
		Top: []event.TypeCount{{EventType: "push", Count: 2}, {EventType: "issues", Count: 1}},
	})
	if got.EventsReceived != 3 || got.LastEventType != "issues" || !got.LastEventAt.Equal(at) {
		t.Fatalf("got = %+v", got)
	}
	if len(got.EventTypes) != 2 || got.EventTypes[0].EventType != "push" || got.EventTypes[0].Count != 2 {
		t.Fatalf("types = %+v", got.EventTypes)
	}
}

func TestNoEventsGivesEmptyArraysNotNull(t *testing.T) {
	got := integrations.GitHub(integrations.GitHubSettings{}, event.SourceSummary{})
	if got.EventTypes == nil || got.LastEventAt != nil || got.EventsReceived != 0 {
		t.Fatalf("got = %+v", got)
	}
}
