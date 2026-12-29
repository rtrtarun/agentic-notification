package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/notification"
)

type novuOutcome struct {
	Status                 int
	Result, Error, Message string
}

type novuFixture struct {
	APIKey   string `json:"apiKey"`
	Workflow string `json:"workflow"`
	Input    struct {
		Title, Message string
		Agent          notification.AgentInfo
		Recipients     []string
	} `json:"input"`
	Request struct {
		Method, Path string
		Headers      map[string]string
		Bodies       []any
	} `json:"request"`
	OKReply string `json:"okReply"`
	Replies []struct {
		Name, Body, Result, Message string
	} `json:"replies"`
	Outcomes       []novuOutcome `json:"outcomes"`
	NetworkError   novuOutcome   `json:"networkError"`
	MultiRecipient []struct {
		Name, Result string
		Statuses     []int
	} `json:"multiRecipient"`
	Fallback []struct {
		Name, Primary, Fallback, Result string
		FallbackCalled                  bool
	} `json:"fallback"`
}

func loadNovuFixture(t *testing.T) novuFixture {
	t.Helper()
	raw, err := os.ReadFile("../../../../docs/contract/providers/novu-trigger.json")
	if err != nil {
		t.Fatal(err)
	}
	var f novuFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Outcomes) == 0 || len(f.MultiRecipient) == 0 || len(f.Fallback) == 0 || len(f.Replies) == 0 || f.OKReply == "" || len(f.Request.Bodies) == 0 {
		t.Fatal("fixture is missing cases")
	}
	return f
}

func (f novuFixture) notification() notification.NotificationRequest {
	return notification.NotificationRequest{Agent: f.Input.Agent, Title: f.Input.Title, Message: f.Input.Message, EmailRecipients: f.Input.Recipients}
}

func (f novuFixture) provider(t *testing.T, url string) *NovuProvider {
	t.Helper()
	p, err := NewNovuProvider(url, f.APIKey, f.Workflow)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func resultOf(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrPermanent):
		return "permanent"
	default:
		return "retry"
	}
}

func checkOutcome(t *testing.T, err error, want novuOutcome) {
	t.Helper()
	if got := resultOf(err); got != want.Result {
		t.Errorf("result = %s, want %s", got, want.Result)
	}
	var text string
	if err != nil {
		text = err.Error()
	}
	if text != want.Error {
		t.Errorf("error = %q, want %q", text, want.Error)
	}
	if got := strings.TrimPrefix(text, ErrPermanent.Error()+": "); got != want.Message {
		t.Errorf("message = %q, want %q", got, want.Message)
	}
}

func TestNovuRequestMatchesSharedFixture(t *testing.T) {
	f := loadNovuFixture(t)
	var bodies []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != f.Request.Method || r.URL.Path != f.Request.Path {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		for name, value := range f.Request.Headers {
			if got := r.Header.Get(name); got != value {
				t.Errorf("header %s does not match the fixture", name)
			}
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		var body any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, body)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, f.OKReply)
	}))
	defer srv.Close()
	p := f.provider(t, srv.URL)
	if err := p.Send(context.Background(), f.notification()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(bodies, f.Request.Bodies) {
		t.Fatalf("bodies = %v, want %v", bodies, f.Request.Bodies)
	}
}

func TestNovuOutcomesMatchSharedFixture(t *testing.T) {
	f := loadNovuFixture(t)
	req := f.notification()
	req.EmailRecipients = req.EmailRecipients[:1]
	for _, c := range f.Outcomes {
		t.Run(fmt.Sprint(c.Status), func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(c.Status)
				if c.Status < 300 {
					_, _ = io.WriteString(w, f.OKReply)
				}
			}))
			defer srv.Close()
			checkOutcome(t, f.provider(t, srv.URL).Send(context.Background(), req), c)
			if calls != 1 {
				t.Errorf("calls = %d, want 1", calls)
			}
		})
	}
	t.Run("network error", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()
		checkOutcome(t, f.provider(t, srv.URL).Send(context.Background(), req), f.NetworkError)
	})
}

// Novu answers 2xx also when it does not run the workflow, so the reply body decides.
func TestNovuReplyBodiesMatchSharedFixture(t *testing.T) {
	f := loadNovuFixture(t)
	req := f.notification()
	req.EmailRecipients = req.EmailRecipients[:1]
	for _, c := range f.Replies {
		t.Run(c.Name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, c.Body)
			}))
			defer srv.Close()
			checkOutcome(t, f.provider(t, srv.URL).Send(context.Background(), req),
				novuOutcome{Result: c.Result, Error: c.Message, Message: c.Message})
		})
	}
}

// A permanent failure must not dead-letter a send that a retry could still deliver.
func TestNovuMultiRecipientOutcomesMatchSharedFixture(t *testing.T) {
	f := loadNovuFixture(t)
	for _, c := range f.MultiRecipient {
		t.Run(c.Name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.Statuses[calls])
				if c.Statuses[calls] < 300 {
					_, _ = io.WriteString(w, f.OKReply)
				}
				calls++
			}))
			defer srv.Close()
			err := f.provider(t, srv.URL).Send(context.Background(), f.notification())
			if got := resultOf(err); got != c.Result || calls != len(c.Statuses) {
				t.Fatalf("result = %s after %d calls, want %s (%v)", got, calls, c.Result, err)
			}
		})
	}
}

func TestNovuFallbackOutcomesMatchSharedFixture(t *testing.T) {
	f := loadNovuFixture(t)
	failures := map[string]error{"ok": nil, "retry": errors.New("try later"), "permanent": fmt.Errorf("%w: refused", ErrPermanent)}
	for _, c := range f.Fallback {
		t.Run(c.Name, func(t *testing.T) {
			primary := &fallbackStub{name: "novu", err: failures[c.Primary]}
			backup := &fallbackStub{name: "smtp", err: failures[c.Fallback]}
			err := NewFallbackProvider(primary, backup).Send(context.Background(), f.notification())
			if got := resultOf(err); got != c.Result || (backup.calls == 1) != c.FallbackCalled {
				t.Fatalf("result = %s, fallback calls = %d (%v)", got, backup.calls, err)
			}
			if c.Result != "ok" && (!strings.Contains(err.Error(), failures[c.Primary].Error()) || !strings.Contains(err.Error(), failures[c.Fallback].Error())) {
				t.Errorf("both failures must be reported: %v", err)
			}
		})
	}
}
