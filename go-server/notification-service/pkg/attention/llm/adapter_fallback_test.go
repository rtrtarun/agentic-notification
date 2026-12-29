package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/claude"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/ollama"
)

// realAdapters builds both provider clients against one fake server.
func realAdapters(t *testing.T, handler http.HandlerFunc) map[string]Completer {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	cl, err := claude.New("test-key", "claude-test-model", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]Completer{"ollama": ollama.NewCompleter(srv.URL, "test-model"), "claude": cl}
}

func TestProviderAdaptersGetNoCallForACriticalEvent(t *testing.T) {
	adapters := realAdapters(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	for name, completer := range adapters {
		t.Run(name, func(t *testing.T) {
			rec := &recorder{next: completer, limit: 10}
			m, _ := newModel(&fake{}, Options{})
			m.completer = rec

			evt := prEvent("critical-1")
			evt.AttentionClass = event.AttentionCritical
			evt.DecisionState = &event.DecisionState{Status: "sent"}
			if _, err := m.Classify(context.Background(), evt); err == nil {
				t.Fatal("classify must refuse a critical event")
			}
			if _, err := m.Summarize(context.Background(), []event.Event{evt}); err != nil {
				t.Fatal(err)
			}
			if _, source, err := m.ExplainSourced(context.Background(), evt); err != nil || source != attention.ModelHeuristic {
				t.Fatalf("explain = %q, %v; want the heuristic", source, err)
			}
			if rec.callCount() != 0 {
				t.Fatalf("a critical event made %d model calls", rec.callCount())
			}
		})
	}
}

func TestHeuristicAnswersWhenAProviderFailsOrTimesOut(t *testing.T) {
	release := make(chan struct{})
	failures := map[string]http.HandlerFunc{
		"fails": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) },
		"times out": func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		},
	}
	want, err := attention.NewHeuristic().Classify(context.Background(), prEvent("e1"))
	if err != nil {
		t.Fatal(err)
	}
	for mode, handler := range failures {
		for name, completer := range realAdapters(t, handler) {
			t.Run(name+" "+mode, func(t *testing.T) {
				rec := &recorder{next: completer, limit: 10}
				m := New(rec, nil, Options{Timeout: 50 * time.Millisecond})
				got, err := m.Classify(context.Background(), prEvent("e1"))
				if err != nil {
					t.Fatal(err)
				}
				if got.Class != want.Class || got.Score != want.Score || got.Model != want.Model {
					t.Fatalf("classification = %+v, want the heuristic answer %+v", got, want)
				}
				if s := m.Status(); rec.callCount() != 1 || s.Fallbacks != 1 {
					t.Fatalf("calls = %d, fallbacks = %d, want 1 and 1", rec.callCount(), s.Fallbacks)
				}
			})
		}
	}
	// Cleanups run last in, first out: this releases the handlers before the servers close.
	t.Cleanup(func() { close(release) })
}

func TestHeuristicAnswersWhenClaudeCutsOrRefusesTheAnswer(t *testing.T) {
	for _, reason := range []string{"max_tokens", "refusal"} {
		t.Run(reason, func(t *testing.T) {
			adapters := realAdapters(t, func(w http.ResponseWriter, _ *http.Request) {
				// The text is a valid classification. Only the stop reason makes it a failure.
				_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"{\\"class\\":\\"background\\",\\"score\\":1,\\"confidence\\":1}"}],"stop_reason":"` + reason + `"}`))
			})
			m := New(adapters["claude"], nil, Options{})
			got, err := m.Classify(context.Background(), prEvent("e1"))
			if err != nil {
				t.Fatal(err)
			}
			if got.Model != attention.ModelHeuristic || m.Status().Fallbacks != 1 {
				t.Fatalf("answered by %s, fallbacks %d; want the heuristic", got.Model, m.Status().Fallbacks)
			}
		})
	}
}
