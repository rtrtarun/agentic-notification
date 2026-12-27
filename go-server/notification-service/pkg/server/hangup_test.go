package server

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// disconnectingProvider ends the webhook request while sending, then fails.
type disconnectingProvider struct{ disconnect context.CancelFunc }

func (d disconnectingProvider) Send(context.Context, notification.NotificationRequest) error {
	d.disconnect()
	return errors.New("provider too slow")
}

func (disconnectingProvider) Name() string { return "disconnecting" }

// liveCountingProvider counts sends and refuses a cancelled context, like a real client.
type liveCountingProvider struct{ countingProvider }

func (l *liveCountingProvider) Send(ctx context.Context, req notification.NotificationRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.countingProvider.Send(ctx, req)
}

func TestCriticalWebhookIsDeliveredWhenTheClientDisconnects(t *testing.T) {
	e := newNotifyEnv(t, nil)
	ctx, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	fallback := &liveCountingProvider{}
	rule := policy.Rule{Name: "push", Locked: true, When: policy.RuleCondition{Source: "github"},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "page"}}
	e.s.eventPipeline = pipeline.New(
		policy.NewEngine([]policy.Rule{rule}),
		delivery.NewService(delivery.NewFallbackProvider(disconnectingProvider{disconnect}, fallback)),
		e.s.eventRepo.(pipeline.EventStore),
		pipeline.Config{DefaultEmailRecipients: []string{workspaceAdr}},
	)

	call(e.s, http.MethodPost, "/webhooks/github", `{}`, func(r *http.Request) {
		withBearer(r)
		r.Header.Set(githubEventHeader, "push")
		r.Header.Set(githubDeliveryHdr, "hangup-1")
		*r = *r.WithContext(ctx)
	})

	if ctx.Err() == nil || fallback.sends != 1 {
		t.Fatalf("client %v, fallback sends = %d, want 1", ctx.Err(), fallback.sends)
	}
	state, err := e.s.eventRepo.(pipeline.EventStore).Lookup(context.Background(), "github-push-hangup-1")
	if err != nil || state != event.ReservationDone {
		t.Fatalf("state = %v, %v; want done", state, err)
	}
}
