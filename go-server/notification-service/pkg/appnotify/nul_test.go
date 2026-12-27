package appnotify

import (
	"context"
	"testing"
)

func TestSubmitStripsNULCharactersBeforeValidating(t *testing.T) {
	p := &fakePipeline{}
	req := taskifyRequest()
	req.Title, req.Body, req.EventType = "Data\x00base down", "bo\x00dy", "task.\x00assigned"
	delete(req.Payload, "priority")
	req.Payload["pri\x00ority"] = "p1_\x00critical"
	if _, err := NewService(p, &fakeDecisions{}).Submit(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := p.events[0]
	if got.Title != "Database down" || got.Body != "body" || got.EventType != "task.assigned" || got.Payload["priority"] != "p1_critical" {
		t.Fatalf("event %#v", got)
	}

	// An identifier is never rewritten: it is refused as before.
	req = taskifyRequest()
	req.UserID = "u\x00-42"
	if _, err := NewService(p, &fakeDecisions{}).Submit(context.Background(), req); !IsInvalid(err) {
		t.Fatalf("want a validation error, got %v", err)
	}
}
