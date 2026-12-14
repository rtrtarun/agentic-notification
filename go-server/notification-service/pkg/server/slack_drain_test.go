package server

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/policy"
)

type drainContacts struct{}

func (drainContacts) Address(_ context.Context, _, _, channel string) (string, error) {
	if channel == "slack" {
		return "U0ANN0001", nil
	}
	return "", nil
}

// slowSlack takes a while to answer and records when it finished.
type slowSlack struct {
	delay    time.Duration
	finished atomic.Bool
}

func (s *slowSlack) Send(context.Context, notification.NotificationRequest) error {
	time.Sleep(s.delay)
	s.finished.Store(true)
	return nil
}

func drainServer(t *testing.T, slack pipeline.TenantSlack) *Server {
	t.Helper()
	engine := policy.NewEngine([]policy.Rule{{
		Name: "escalations", Locked: true, When: policy.RuleCondition{Source: "taskify", EventType: "task.escalated"},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "escalation"},
	}})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	p := pipeline.New(engine, delivery.NewService(&delivery.StubProvider{}), event.NewInMemoryRepository(), pipeline.Config{}).
		WithLogger(logger).WithTenants(pipeline.Tenants{Contacts: drainContacts{}, Slack: slack})
	return &Server{eventPipeline: p, logger: logger}
}

func criticalDrainEvent() event.Event {
	return event.Event{
		ID: "d1", Source: "taskify", EventType: "task.escalated", TenantID: "acme", RecipientID: "u1",
		IdempotencyKey: "key-d1", Title: "Escalated", Body: "Body",
	}
}

func TestCriticalSlackIsDrainedOnShutdown(t *testing.T) {
	slack := &slowSlack{delay: 200 * time.Millisecond}
	s := drainServer(t, slack)
	if _, err := s.eventPipeline.Handle(context.Background(), criticalDrainEvent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if slack.finished.Load() {
		t.Fatal("the Slack send should still be running")
	}
	var finishedWhenDBClosed bool
	s.closers = []func() error{func() error { finishedWhenDBClosed = slack.finished.Load(); return nil }}
	if err := s.closeAll(); err != nil {
		t.Fatal(err)
	}
	if !finishedWhenDBClosed {
		t.Fatal("the closers (the database) ran before the background Slack send finished")
	}
}

func TestCloseAllWithoutPipelineOrSends(t *testing.T) {
	if err := (&Server{}).closeAll(); err != nil {
		t.Fatal(err)
	}
	if err := drainServer(t, &slowSlack{}).closeAll(); err != nil {
		t.Fatal(err)
	}
}
