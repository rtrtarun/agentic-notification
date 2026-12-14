//go:build integration

package insights

import (
	"context"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

// TestPostgresTenantFeedbackContract runs the hand-counted fixture against PostgreSQL. It uses an
// isolated database because other packages clear the shared events table while they run.
func TestPostgresTenantFeedbackContract(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	tenantFeedbackContract(t, event.NewPostgresRepository(conn), feedback.NewPostgresStore(conn), NewPostgresTenantFeedbackStore(conn))
}

// TestPostgresMalformedLabels stores labels that are a scalar, an object, null and a number and
// checks the query neither fails nor drops the notification: each counts once under the null label.
func TestPostgresMalformedLabels(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx := context.Background()
	repo := event.NewPostgresRepository(conn)
	at := time.Now().UTC().Add(-time.Minute)
	for i, labels := range []any{"backend", map[string]any{"a": "b"}, nil, 7, true, []any{1, 2}} {
		e := fixtureEvent("ml-"+string(rune('a'+i)), "fbk-malformed", "task.assigned", event.AttentionStandard, event.DecisionSent, "u"+string(rune('a'+i)), at, nil)
		e.Payload["labels"] = labels
		if err := repo.Save(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := NewPostgresTenantFeedbackStore(conn).FeedbackGroups(ctx, "fbk-malformed", at.Add(-time.Hour), 10)
	if err != nil {
		t.Fatalf("malformed labels failed the query: %v", err)
	}
	sameGroups(t, got, []FeedbackGroup{{EventType: "task.assigned", Label: nil, Delivered: 6, Users: 6}})
}
