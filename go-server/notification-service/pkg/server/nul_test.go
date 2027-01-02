package server

import (
	"context"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/policy"
)

type nulProvider struct {
	sent []notification.NotificationRequest
}

func (p *nulProvider) Send(_ context.Context, req notification.NotificationRequest) error {
	p.sent = append(p.sent, req)
	return nil
}

func (p *nulProvider) Name() string { return "recording" }

// A critical event carrying U+0000 is delivered inline and stored, on every HTTP way in.
func TestACriticalEventWithNULCharactersIsDeliveredAndStored(t *testing.T) {
	s := agentServer(t)
	provider := &nulProvider{}
	repo := event.NewInMemoryRepository()
	s.eventRepo = repo
	s.eventPipeline = pipeline.New(policy.NewEngine([]policy.Rule{{
		Name: "outage",
		When: policy.RuleCondition{PayloadMatch: []policy.Predicate{{Field: "title", Value: "Database down"}}},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "outage"},
	}}), delivery.NewService(provider), repo, pipeline.Config{DefaultEmailRecipients: []string{"ops@example.com"}})

	rr := call(s, http.MethodPost, apiEventsPath,
		`{"id":"nul-1","eventType":"agent.al\u0000arm","agentName":"o\u0000ps","repository":"acme/\u0000api",`+
			`"payload":{"ti\u0000tle":"Database\u0000 down","list":[{"k\u0000":"v\u0000"}]}}`, withKey)
	if rr.Code != http.StatusAccepted || !strings.Contains(rr.Body.String(), `"status":"sent"`) {
		t.Fatalf("got %d %s", rr.Code, rr.Body.String())
	}
	if len(provider.sent) != 1 {
		t.Fatalf("want one inline delivery, got %d", len(provider.sent))
	}
	if msg := provider.sent[0].Title + provider.sent[0].Message; strings.ContainsRune(msg, 0) {
		t.Fatalf("the alert still carries U+0000: %q", msg)
	}
	stored, err := eventtest.All(context.Background(), repo)
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored %d events, %v", len(stored), err)
	}
	got := stored[0]
	if got.AttentionClass != event.AttentionCritical || got.EventType != "agent.alarm" || got.AgentName != "ops" ||
		got.Repository != "acme/api" || got.Payload["title"] != "Database down" {
		t.Fatalf("stored %#v", got)
	}
	item := got.Payload["list"].([]any)[0].(map[string]any)
	if item["k"] != "v" {
		t.Fatalf("nested value %#v", item)
	}
	// The same id again is still a redelivery.
	if rr := call(s, http.MethodPost, apiEventsPath, `{"id":"nul-1","eventType":"agent.alarm"}`, withKey); rr.Code != http.StatusOK {
		t.Fatalf("redelivery: %d %s", rr.Code, rr.Body.String())
	}
}

// The same for an app notification, through the server's own pipeline, rules and mail provider.
func TestACriticalAppNotificationWithNULCharactersIsDeliveredAndStored(t *testing.T) {
	e := newNotifyEnv(t, nil)
	e.setUpTaskify(t)

	out := e.notify(t, notifyBody("nul-fire", "task.\x00updated", func(m map[string]any) {
		m["title"], m["body"] = "Server\x00 on fire", "Pager\x00 says so"
		delete(payloadOf(m), "priority")
		payloadOf(m)["pri\x00ority"] = "p1_\x00critical"
		payloadOf(m)["nested"] = map[string]any{"\x00": map[string]any{"\x00": "v\x00"}}
	}), http.StatusAccepted)
	if out.AttentionClass != "critical" || out.DecisionStatus != "sent" {
		t.Fatalf("got %+v", out)
	}
	msgs := e.mail.sent()
	if len(msgs) != 1 || strings.Join(msgs[0].rcpts, ",") != notifyAddr {
		t.Fatalf("want one inline send to the person, got %+v", msgs)
	}
	if strings.ContainsRune(msgs[0].data, 0) || !strings.Contains(msgs[0].data, "Pager says so") {
		t.Fatalf("message %q", msgs[0].data)
	}
	repo, ok := e.s.eventRepo.(*event.InMemoryRepository)
	if !ok {
		t.Fatalf("repository %T", e.s.eventRepo)
	}
	stored, err := repo.ListTenantSince(context.Background(), notifyTenant, time.Time{})
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored %d, %v", len(stored), err)
	}
	if got := stored[0]; got.ID != out.ID || got.Title != "Server on fire" || got.EventType != "task.updated" || got.Payload["priority"] != "p1_critical" {
		t.Fatalf("stored %#v", got)
	}
}
