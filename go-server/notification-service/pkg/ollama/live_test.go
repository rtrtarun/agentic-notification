//go:build live

package ollama

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// The adapter check of milestone 49b against a real Ollama server. It is skipped
// unless LIVE_OLLAMA_URL is set. LIVE_OLLAMA_MODEL chooses the model.
func TestLiveCompleterReturnsJSON(t *testing.T) {
	url := os.Getenv("LIVE_OLLAMA_URL")
	if url == "" {
		t.Skip("set LIVE_OLLAMA_URL")
	}
	// The first call loads the model, so the deadline is long.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	c := NewCompleter(url, os.Getenv("LIVE_OLLAMA_MODEL"))
	start := time.Now()
	text, err := c.Complete(ctx, "Answer with one JSON object and nothing else.", `Reply {"ok":true}`, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: latency %s", c.Name(), time.Since(start).Round(time.Millisecond))
	if !json.Valid([]byte(text)) {
		t.Fatalf("answer is not JSON: %q", text)
	}
}
