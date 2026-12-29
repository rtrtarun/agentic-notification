//go:build live

package llm

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/claude"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/ollama"
)

// The live checks of milestone 49b. They call a real model, so the owner runs
// them. A provider is skipped unless its LIVE_* variables are set:
//
//	LIVE_OLLAMA_URL, LIVE_OLLAMA_MODEL        a local Ollama server
//	LIVE_ANTHROPIC_API_KEY, LIVE_ATTENTION_MODEL  the Claude API
//	LIVE_ATTENTION_TIMEOUT                    deadline for one call (default 5s)

// Calls that one provider can make in one run, well under the cap of 200 (owner decision D1).
const liveCallLimit = 20

// Values that must not leave the service. Each one has a shape that redact knows.
const (
	canaryEmail  = "canary.person@example.com"
	canaryToken  = "ghp_" + "CANARYabcdefghijklmnopqrstuvwxyz12"
	canarySecret = "CANARYSECRETVALUE1234"
)

func liveProviders(t *testing.T) map[string]Completer {
	t.Helper()
	out := map[string]Completer{}
	if url := os.Getenv("LIVE_OLLAMA_URL"); url != "" {
		out["ollama"] = ollama.NewCompleter(url, os.Getenv("LIVE_OLLAMA_MODEL"))
	}
	if key := os.Getenv("LIVE_ANTHROPIC_API_KEY"); key != "" {
		c, err := claude.New(key, os.Getenv("LIVE_ATTENTION_MODEL"), "")
		if err != nil {
			t.Fatal(err)
		}
		out["claude"] = c
	}
	if len(out) == 0 {
		t.Skip("set LIVE_OLLAMA_URL or LIVE_ANTHROPIC_API_KEY")
	}
	return out
}

func liveTimeout(t *testing.T) time.Duration {
	t.Helper()
	v := os.Getenv("LIVE_ATTENTION_TIMEOUT")
	if v == "" {
		return defaultTimeout
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		t.Fatalf("invalid LIVE_ATTENTION_TIMEOUT: %q", v)
	}
	return d
}

func canaryEvent(id string) event.Event {
	evt := prEvent(id)
	evt.Payload["pull_request"] = map[string]any{
		"title": "Rotate " + canaryToken + " for " + canaryEmail +
			" see https://ci.example.com/run?secret=" + canarySecret,
	}
	evt.DecisionState = &event.DecisionState{Status: "digest", Reason: "low priority"}
	return evt
}

func TestLiveModelAnswersRedactsAndSkipsCritical(t *testing.T) {
	for name, completer := range liveProviders(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			rec := &recorder{next: completer, limit: liveCallLimit}
			m := New(rec, nil, Options{Timeout: liveTimeout(t)})
			evt := canaryEvent("live-1")
			timed := func(task string, run func() (string, error)) {
				start := time.Now()
				source, err := run()
				if err != nil {
					t.Fatalf("%s: %v", task, err)
				}
				t.Logf("%s: %s, latency %s, answered by %s", rec.Name(), task, time.Since(start).Round(time.Millisecond), source)
			}
			timed("classify", func() (string, error) {
				c, err := m.Classify(ctx, evt)
				return c.Model, err
			})
			timed("summarize", func() (string, error) {
				s, err := m.Summarize(ctx, []event.Event{evt})
				return s.Model, err
			})
			timed("explain", func() (string, error) {
				_, source, err := m.ExplainSourced(ctx, evt)
				return source, err
			})
			status := m.Status()
			t.Logf("calls %d, fallbacks %d, last error %q", status.Calls, status.Fallbacks, status.LastError)
			if status.Fallbacks == status.Calls {
				t.Errorf("the model answered nothing; last error: %s", status.LastError)
			}

			sent := rec.sent()
			if sent == "" {
				t.Fatal("no prompt was recorded")
			}
			for _, canary := range []string{canaryEmail, canaryToken, canarySecret} {
				if strings.Contains(sent, canary) {
					t.Errorf("a canary value left the service: %s", canary)
				}
			}

			before := rec.callCount()
			critical := canaryEvent("live-critical")
			critical.AttentionClass = event.AttentionCritical
			if _, err := m.Classify(ctx, critical); err == nil {
				t.Error("classify must refuse a critical event")
			}
			if _, err := m.Summarize(ctx, []event.Event{critical}); err != nil {
				t.Errorf("summarize: %v", err)
			}
			if _, source, err := m.ExplainSourced(ctx, critical); err != nil || source != attention.ModelHeuristic {
				t.Errorf("explain critical = %q, %v; want the heuristic", source, err)
			}
			if got := rec.callCount() - before; got != 0 {
				t.Errorf("a critical event made %d model calls", got)
			}
		})
	}
}

func TestLiveModelTimeoutRateCapAndBreaker(t *testing.T) {
	for name, completer := range liveProviders(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			rec := &recorder{next: completer, limit: liveCallLimit}
			now := time.Now()
			m := New(rec, nil, Options{Timeout: time.Millisecond, Now: func() time.Time { return now }})
			classify := func() string {
				c, err := m.Classify(ctx, prEvent("live-2"))
				if err != nil {
					t.Fatalf("classify: %v", err)
				}
				return c.Model
			}

			// A deadline that no model can meet: the heuristic answers and the breaker opens.
			for i := 0; i < defaultThreshold; i++ {
				if got := classify(); got != attention.ModelHeuristic {
					t.Fatalf("answered by %s within 1ms", got)
				}
			}
			calls := rec.callCount()
			classify()
			if s := m.Status(); s.Breaker != "open" || rec.callCount() != calls {
				t.Fatalf("breaker = %s, calls %d then %d", s.Breaker, calls, rec.callCount())
			}

			// The cooldown ends and the deadline is real again: the breaker closes.
			now = now.Add(defaultCooldown + time.Second)
			m.opts.Timeout = liveTimeout(t)
			if got := classify(); got == attention.ModelHeuristic {
				t.Fatalf("no answer after the cooldown: %s", m.Status().LastError)
			}
			if s := m.Status(); s.Breaker != "closed" {
				t.Fatalf("breaker = %s, want closed", s.Breaker)
			}

			capped := New(rec, nil, Options{Timeout: liveTimeout(t), MaxCallsPerMinute: 1})
			before := rec.callCount()
			for i := 0; i < 2; i++ {
				if _, err := capped.Classify(ctx, prEvent("live-3")); err != nil {
					t.Fatal(err)
				}
			}
			if got := rec.callCount() - before; got != 1 {
				t.Errorf("rate cap of 1 let %d calls through", got)
			}
			t.Logf("%s: %d model calls in this check", rec.Name(), rec.callCount())
		})
	}
}
