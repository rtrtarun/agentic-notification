package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
)

// The server wires the contact directory into the dispatcher, so a queued tenant job is claimed
// (without WithRecipients it would sit untouched), while the console's delivery list never shows it.
func TestServerDispatcherClaimsTenantJobsAndConsoleNeverListsThem(t *testing.T) {
	s := newDeliveryServer(t, nil)
	ctx := context.Background()
	now := time.Now()
	ok, err := s.deliveryStore.Enqueue(ctx, delivery.Job{
		ID: delivery.NewJobID(), EventID: "n-wired", Channel: delivery.ChannelEmail, Class: "standard", Title: "t", Message: "m",
		Status: delivery.StatusPending, NextAttemptAt: now.Add(-time.Minute), CreatedAt: now, UpdatedAt: now,
		TenantID: "acme", RecipientID: "u1",
	})
	if err != nil || !ok {
		t.Fatalf("enqueue: %v %v", ok, err)
	}
	list := decode[deliveriesBody](t, inboxCall(s, http.MethodGet, "/api/deliveries", ""))
	if len(list.Deliveries) != 0 || len(list.Counts) != 0 {
		t.Fatalf("the console must not see tenant jobs: %+v", list)
	}
	if n, err := s.dispatcher.RunOnce(ctx); err != nil || n != 1 {
		t.Fatalf("RunOnce = %d, %v; want the tenant job claimed", n, err)
	}
}
