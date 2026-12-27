package feedback

import (
	"context"
	"errors"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
)

func TestTenantFeedbackStripsNULFromTheReasonAndRefusesItInTheNotificationID(t *testing.T) {
	store := NewMemoryStore()
	svc := NewTenantService(store, event.NewInMemoryRepository())
	ctx := context.Background()
	in := TenantInput{TenantID: "acme", UserID: "u1", TaskID: "T-1", Signal: SignalOpened, Reason: "no\x00isy"}
	if err := svc.Record(ctx, in); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ListTenant(ctx, "acme", Filter{})
	if err != nil || len(rows) != 1 || rows[0].Reason != "noisy" {
		t.Fatalf("stored %#v %v", rows, err)
	}
	in.NotificationID = "n-\x00"
	if err := svc.Record(ctx, in); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an identifier is refused, not rewritten: %v", err)
	}
}
