//go:build live

package claude

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// The adapter check of milestone 49b against the Claude API. It is skipped unless
// LIVE_ANTHROPIC_API_KEY is set. LIVE_ATTENTION_MODEL chooses the model.
// It makes two requests; the API refuses the second one.
func TestLiveClientAcceptsARequestAndReportsOnlyTheStatus(t *testing.T) {
	key := os.Getenv("LIVE_ANTHROPIC_API_KEY")
	if key == "" {
		t.Skip("set LIVE_ANTHROPIC_API_KEY")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c, err := New(key, os.Getenv("LIVE_ATTENTION_MODEL"), "")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := c.Complete(ctx, "Answer in one word.", "Say ready.", false); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: latency %s", c.Name(), time.Since(start).Round(time.Millisecond))

	unknown, err := New(key, "no-such-model", "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = unknown.Complete(ctx, "Answer in one word.", "Say ready.", false)
	if err == nil || !strings.Contains(err.Error(), "status") || strings.Contains(err.Error(), key) {
		t.Fatalf("an unknown model must fail with the status only, got %v", err)
	}
}
