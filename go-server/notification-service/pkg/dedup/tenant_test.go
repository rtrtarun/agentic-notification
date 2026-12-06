package dedup

import (
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
)

func tenantEvt(id, tenant, user string) event.Event {
	return event.Event{
		ID: id, Source: "taskify", EventType: "task.assigned", TenantID: tenant, RecipientID: user,
		Title: "Assigned", Body: "You have a task", Payload: map[string]any{"taskId": "T1", "jobId": "J1"},
	}
}

// Workspace keys are also read by the Java service through the shared Redis store: they must
// stay byte for byte what they were before tenant events existed.
func TestWorkspaceKeysAreByteForByteUnchanged(t *testing.T) {
	push := event.Event{Source: "github", EventType: "push", Repository: "octo/repo",
		Payload: map[string]any{"after": "abc123", "action": ""}}
	pr := prEvent("a", 7, "opened")
	issue := event.Event{Source: "github", EventType: "issues", Repository: "r",
		Payload: map[string]any{"issue": map[string]any{"number": float64(5)}, "action": "closed"}}
	explicitDefault := prEvent("b", 7, "opened")
	explicitDefault.TenantID = "default"
	for _, c := range []struct {
		evt              event.Event
		thread, dedupKey string
	}{
		{push, "github:octo/repo", "github:octo/repo|push||abc123"},
		{pr, "github:octo/repo:7", "github:octo/repo:7|pull_request|opened|"},
		{issue, "github:r:5", "github:r:5|issues|closed|"},
		{explicitDefault, "github:octo/repo:7", "github:octo/repo:7|pull_request|opened|"},
	} {
		if got := ThreadID(c.evt); got != c.thread {
			t.Errorf("ThreadID = %q, want %q", got, c.thread)
		}
		if got := DedupKey(c.evt); got != c.dedupKey {
			t.Errorf("DedupKey = %q, want %q", got, c.dedupKey)
		}
	}
}

func TestTenantKeyText(t *testing.T) {
	e := tenantEvt("n1", "acme", "u1")
	if got, want := ThreadID(e), "t|acme|u1|taskify:T1"; got != want {
		t.Errorf("ThreadID = %q, want %q", got, want)
	}
	if got, want := DedupKey(e), "t|acme|u1|taskify|task.assigned|T1|9dc63529439a15dd"; got != want {
		t.Errorf("DedupKey = %q, want %q", got, want)
	}
}

func TestTenantSubjectFallsBackToJobIDThenEmpty(t *testing.T) {
	e := tenantEvt("n1", "acme", "u1")
	e.Payload = map[string]any{"jobId": "J9"}
	if got := ThreadID(e); got != "t|acme|u1|taskify:J9" {
		t.Errorf("jobId subject: %q", got)
	}
	e.Payload = map[string]any{"taskId": 42, "other": "x"} // not a string: ignored
	if got := ThreadID(e); got != "t|acme|u1|taskify:" {
		t.Errorf("no subject: %q", got)
	}
	e.Title, e.Body = "", ""
	if got := DedupKey(e); got != "t|acme|u1|taskify|task.assigned||6e340b9cffb37a98" {
		t.Errorf("empty subject and text: %q", got)
	}
}

func TestTenantKeysNeverCollideWithWorkspaceKeys(t *testing.T) {
	if !strings.HasPrefix(DedupKey(tenantEvt("n1", "acme", "u1")), "t|") || !strings.HasPrefix(ThreadID(tenantEvt("n1", "acme", "u1")), "t|") {
		t.Fatal("tenant keys start with t|")
	}
	ws := event.Event{Source: "t", Repository: "acme", EventType: "x", Payload: map[string]any{}}
	if DedupKey(ws) == DedupKey(tenantEvt("n1", "acme", "u1")) {
		t.Fatal("collision")
	}
}

func TestTenantDedupIsPerPersonAndPerText(t *testing.T) {
	d := NewMemoryDeduper(0)
	if check(d, tenantEvt("a", "acme", "u1")).Duplicate {
		t.Fatal("first is never a duplicate")
	}
	if res := check(d, tenantEvt("b", "acme", "u1")); !res.Duplicate || res.OriginalID != "a" {
		t.Fatalf("same person, task and text must merge: %+v", res)
	}
	if check(d, tenantEvt("c", "acme", "u2")).Duplicate {
		t.Fatal("another person is not a repeat")
	}
	if check(d, tenantEvt("d", "other", "u1")).Duplicate {
		t.Fatal("another tenant is not a repeat")
	}
	changed := tenantEvt("e", "acme", "u1")
	changed.Body = "Due tomorrow"
	if check(d, changed).Duplicate {
		t.Fatal("different text is a different fact")
	}
}
