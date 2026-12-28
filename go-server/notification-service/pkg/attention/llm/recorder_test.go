package llm

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

// errCallLimit stops a run before it spends more than its cap (owner decision D1).
var errCallLimit = errors.New("recording completer: call limit reached")

// recorder wraps a real Completer. It records each outbound prompt before the
// client gets it, counts the calls and refuses calls above its limit.
type recorder struct {
	next  Completer
	limit int // zero means no calls are allowed

	mu      sync.Mutex
	calls   int
	prompts []string
}

func (r *recorder) Name() string { return r.next.Name() }

func (r *recorder) Complete(ctx context.Context, system, user string, wantJSON bool) (string, error) {
	r.mu.Lock()
	if r.calls >= r.limit {
		r.mu.Unlock()
		return "", errCallLimit
	}
	r.calls++
	r.prompts = append(r.prompts, system+"\n"+user)
	r.mu.Unlock()
	return r.next.Complete(ctx, system, user, wantJSON)
}

func (r *recorder) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// sent is every prompt that left, joined into one string for searches.
func (r *recorder) sent() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.prompts, "\n")
}

func TestRecorderKeepsEachPromptAndStopsAtItsLimit(t *testing.T) {
	f := &fake{replies: []string{"one", "two"}}
	r := &recorder{next: f, limit: 2}
	for _, user := range []string{"first", "second"} {
		if _, err := r.Complete(context.Background(), "system", user, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Complete(context.Background(), "system", "third", false); !errors.Is(err, errCallLimit) {
		t.Fatalf("third call error = %v, want the call limit", err)
	}
	if r.callCount() != 2 || f.callCount() != 2 {
		t.Fatalf("calls = %d, forwarded = %d, want 2 and 2", r.callCount(), f.callCount())
	}
	if got := r.sent(); !strings.Contains(got, "first") || !strings.Contains(got, "second") || strings.Contains(got, "third") {
		t.Fatalf("recorded prompts = %q", got)
	}
	if r.Name() != f.Name() {
		t.Fatalf("name = %q", r.Name())
	}
}
