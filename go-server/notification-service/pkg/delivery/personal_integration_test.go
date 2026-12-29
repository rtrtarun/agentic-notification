//go:build integration

package delivery

import (
	"context"
	"testing"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// The Java dispatcher and an older release tell a workspace job from a personal job by
// recipient_id. Thus a console job without a recipient must store NULL, not an empty string.
func TestPostgresWorkspaceJobHasNullRecipient(t *testing.T) {
	conn := dbtest.Open(t)
	ctx := context.Background()
	const eventID = "m47d-null-recipient"
	clean := func() {
		if _, err := conn.ExecContext(ctx, `DELETE FROM delivery_jobs WHERE event_id = $1`, eventID); err != nil {
			t.Fatal(err)
		}
	}
	clean()
	t.Cleanup(clean)

	outbox := NewOutbox(NewPostgresStore(conn), Targets{}, nil)
	if err := outbox.RecordDirect(ctx, Message{EventID: eventID, Class: "critical", Title: "t"}, "webhook+email", nil); err != nil {
		t.Fatal(err)
	}
	var null bool
	if err := conn.QueryRowContext(ctx, `SELECT recipient_id IS NULL FROM delivery_jobs WHERE event_id = $1`, eventID).Scan(&null); err != nil {
		t.Fatal(err)
	}
	if !null {
		t.Fatal("a workspace job stored a recipient")
	}
}
