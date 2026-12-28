package agentpulse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const testKey = "sdk-unit-test-key"

// roundTripFunc is a fake transport: no network, and every request is seen by the test.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// recorder answers every request with one fixed answer and keeps each request body.
type recorder struct {
	mu      sync.Mutex
	status  int
	body    string
	header  http.Header
	err     error
	bodies  []map[string]any
	headers []http.Header
	paths   []string
}

func (rec *recorder) RoundTrip(r *http.Request) (*http.Response, error) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	rec.headers = append(rec.headers, r.Header.Clone())
	rec.paths = append(rec.paths, r.URL.RequestURI())
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		rec.bodies = append(rec.bodies, m)
	}
	if rec.err != nil {
		return nil, rec.err
	}
	status := rec.status
	if status == 0 {
		status = http.StatusAccepted
	}
	h := rec.header
	if h == nil {
		h = http.Header{}
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(rec.body)), Request: r}, nil
}

func newTestClient(t *testing.T, rt http.RoundTripper, logger *slog.Logger) *Client {
	t.Helper()
	c, err := New(Config{
		BaseURL: "http://agentpulse.test/", APIKey: testKey, AgentName: "unit",
		HTTPClient: &http.Client{Transport: rt}, Logger: logger,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestNewChecksTheConfigAndSetsDefaults(t *testing.T) {
	bad := []Config{
		{BaseURL: "agentpulse.test", APIKey: "k"},
		{BaseURL: "ftp://agentpulse.test", APIKey: "k"},
		{BaseURL: "http://agentpulse.test", APIKey: "  "},
		{BaseURL: "http://agentpulse.test", APIKey: "k", Timeout: -time.Second},
		{BaseURL: "http://agent pulse.test/%zz", APIKey: "k"},
	}
	for _, cfg := range bad {
		if _, err := New(cfg); err == nil {
			t.Errorf("New(%q) gave no error", cfg.BaseURL)
		}
	}
	c, err := New(Config{BaseURL: " https://agentpulse.test/// ", APIKey: "k"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if c.baseURL != "https://agentpulse.test" || c.source != DefaultSource || c.timeout != DefaultTimeout {
		t.Errorf("defaults: got %q %q %v", c.baseURL, c.source, c.timeout)
	}
	if c.http == http.DefaultClient || c.http.Timeout != DefaultTimeout {
		t.Errorf("the SDK must use its own client with the time limit")
	}
}

func TestACallerClientIsUsedButNeverFollowsARedirect(t *testing.T) {
	calls := 0
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		h := http.Header{"Location": []string{"http://elsewhere.test/steal"}}
		return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(`{"error":"moved"}`)), Request: r}, nil
	})
	followed := false
	caller := &http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error { followed = true; return nil }}
	c, err := New(Config{BaseURL: "http://agentpulse.test", APIKey: testKey, HTTPClient: caller})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = c.Trace(context.Background(), "run-1")
	var sdkErr *Error
	if !errors.As(err, &sdkErr) || sdkErr.Status != http.StatusFound {
		t.Fatalf("got %v, want an *Error with status 302", err)
	}
	if calls != 1 || followed {
		t.Fatalf("the redirect was followed: %d calls, followed=%v", calls, followed)
	}
	if caller.CheckRedirect == nil {
		t.Fatalf("the caller's client was changed")
	}
}

func TestToolDurationComesFromTheClock(t *testing.T) {
	rec := &recorder{body: `{"status":"accepted"}`}
	c := newTestClient(t, rec, nil)
	start := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	ticks := []time.Time{start, start.Add(1500 * time.Millisecond)}
	c.now = func() time.Time { next := ticks[0]; ticks = ticks[1:]; return next }

	run := c.Run(RunOptions{TraceID: "t"})
	if err := run.Tool(context.Background(), "web_search", 0, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("Tool: %v", err)
	}
	meta := rec.bodies[0]["metadata"].(map[string]any)
	if meta["duration_ms"] != 1500.0 || meta["attempt"] != 1.0 || meta["tool_name"] != "web_search" {
		t.Fatalf("metadata = %v", meta)
	}
	if rec.bodies[0]["eventType"] != "tool.call" {
		t.Fatalf("eventType = %v", rec.bodies[0]["eventType"])
	}
}

func TestToolGivesBackTheAgentsErrorEvenWhenThePublishFails(t *testing.T) {
	rec := &recorder{err: errors.New("dial tcp: connection refused")}
	c := newTestClient(t, rec, nil)
	run := c.Run(RunOptions{TraceID: "t"})
	agentErr := errors.New("search failed")

	if err := run.Tool(context.Background(), "web_search", 2, func(context.Context) error { return agentErr }); err != agentErr {
		t.Fatalf("Tool returned %v, want the agent's own error", err)
	}
	published, err := run.TimeTool(context.Background(), Telemetry{ToolName: "x"}, func(context.Context) error { return errors.New("") })
	if err == nil || published.Answer != nil {
		t.Fatalf("TimeTool: answer %v, err %v", published.Answer, err)
	}
	var sdkErr *Error
	if !errors.As(published.Err, &sdkErr) || sdkErr.Message != unreachableText {
		t.Fatalf("publish error = %v", published.Err)
	}
	if got := rec.bodies[0]["metadata"].(map[string]any)["error"]; got != "search failed" {
		t.Fatalf("error = %v", got)
	}
	if got := rec.bodies[1]["metadata"].(map[string]any)["error"]; got != toolFailedText {
		t.Fatalf("an empty error text gives %v", got)
	}
	if rec.bodies[1]["parentEventId"] != "t-001" {
		t.Fatalf("the chain did not continue: %v", rec.bodies[1])
	}
}

func TestConcurrentStepsChainInCallOrder(t *testing.T) {
	rec := &recorder{body: `{"status":"accepted"}`}
	c := newTestClient(t, rec, nil)
	run := c.Run(RunOptions{TraceID: "par"})
	const steps = 40
	var wg sync.WaitGroup
	for i := 0; i < steps; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := run.Plan(context.Background(), Telemetry{}); err != nil {
				t.Errorf("Plan: %v", err)
			}
		}()
	}
	wg.Wait()
	parents := map[string]any{}
	for _, b := range rec.bodies {
		parents[b["id"].(string)] = b["parentEventId"]
	}
	if len(parents) != steps {
		t.Fatalf("got %d distinct ids, want %d", len(parents), steps)
	}
	for i := 1; i <= steps; i++ {
		id := fmt.Sprintf("par-%03d", i)
		want := any(nil)
		if i > 1 {
			want = fmt.Sprintf("par-%03d", i-1)
		}
		if parents[id] != want {
			t.Fatalf("%s has parent %v, want %v", id, parents[id], want)
		}
	}
	if run.LastEventID() != fmt.Sprintf("par-%03d", steps) {
		t.Fatalf("LastEventID = %s", run.LastEventID())
	}
}

func TestTheKeyIsNeverInAnErrorOrALogRecord(t *testing.T) {
	answers := []*recorder{
		{status: 401, body: `{"error":"bad key ` + testKey + `"}`},
		{status: 500, body: `{"error":"detail ` + testKey + `"}`},
		{status: 503, body: `{"error":"busy ` + testKey + `"}`, header: http.Header{"Retry-After": []string{"5"}}},
		{err: fmt.Errorf("proxy said %s", testKey)},
		{status: 200, body: "<html>" + testKey + "</html>"},
	}
	for _, rec := range answers {
		var logs bytes.Buffer
		c := newTestClient(t, rec, slog.New(slog.NewTextHandler(&logs, nil)))
		_, err := c.Publish(context.Background(), Event{ID: "x"})
		if err == nil {
			t.Fatalf("no error for %+v", rec)
		}
		if strings.Contains(err.Error(), testKey) || strings.Contains(fmt.Sprintf("%v %+v", err, err), testKey) {
			t.Fatalf("the error contains the key: %v", err)
		}
		if strings.Contains(logs.String(), testKey) {
			t.Fatalf("a log record contains the key: %s", logs.String())
		}
		if !strings.Contains(logs.String(), "agentpulse call failed") || !strings.Contains(logs.String(), "call=publish") {
			t.Fatalf("no warning was logged: %q", logs.String())
		}
		if rec.headers[0].Get(apiKeyHeader) != testKey {
			t.Fatalf("the key was not sent in %s", apiKeyHeader)
		}
	}
}

func TestRetryAfterIsReadAsWholeSeconds(t *testing.T) {
	cases := map[string]time.Duration{
		"7": 7 * time.Second, " 30 ": 30 * time.Second, "0": 0, "": 0, "abc": 0, "-1": 0, "1.5": 0,
		"Wed, 21 Oct 2026 07:28:00 GMT": 0, "99999999999999999999999": 0,
	}
	for value, want := range cases {
		h := http.Header{}
		if value != "" {
			h.Set("Retry-After", value)
		}
		if got := retryAfter(h); got != want {
			t.Errorf("Retry-After %q gives %v, want %v", value, got, want)
		}
	}
}

func TestDescribeAndCut(t *testing.T) {
	if got := describe(400, []byte(`{"error":42}`)); got != "request refused (status 400)" {
		t.Errorf("a non-text error gives %q", got)
	}
	if got := describe(404, nil); got != "request refused (status 404)" {
		t.Errorf("an empty body gives %q", got)
	}
	if got := describe(401, []byte(`{"error":"x"}`)); got != keyRejectedText {
		t.Errorf("401 gives %q", got)
	}
	long := strings.Repeat("é", 400)
	if got := cut(long); len([]rune(got)) != maxErrorTextRune || !strings.HasPrefix(long, got) {
		t.Errorf("cut gives %d characters", len([]rune(got)))
	}
	if got := cut("short"); got != "short" {
		t.Errorf("cut changed a short text: %q", got)
	}
}

func TestFailEndsTheRun(t *testing.T) {
	rec := &recorder{body: `{"status":"accepted"}`}
	c := newTestClient(t, rec, nil)
	run := c.Run(RunOptions{TraceID: "t", Repository: "acme/api"})
	if _, err := run.Fail(context.Background(), errors.New("out of budget")); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if ans, err := run.Fail(context.Background(), nil); ans != nil || err != nil {
		t.Fatalf("a second Fail sent something")
	}
	if ans, err := run.Complete(context.Background(), Telemetry{}); ans != nil || err != nil {
		t.Fatalf("Complete after Fail sent something")
	}
	if len(rec.bodies) != 1 {
		t.Fatalf("got %d requests, want 1", len(rec.bodies))
	}
	b := rec.bodies[0]
	meta := b["metadata"].(map[string]any)
	if b["eventType"] != "agent.failed" || meta["step_kind"] != StepToolCall || meta["error"] != "out of budget" || b["repository"] != "acme/api" {
		t.Fatalf("body = %v", b)
	}
}

func TestAnUnknownStepKindSendsNothingAndKeepsTheSequence(t *testing.T) {
	rec := &recorder{body: `{"status":"accepted"}`}
	c := newTestClient(t, rec, nil)
	run := c.Run(RunOptions{TraceID: "t"})
	if _, err := run.Event(context.Background(), Step{EventType: "x", StepKind: "dance"}); !errors.Is(err, ErrUnknownStepKind) {
		t.Fatalf("got %v, want ErrUnknownStepKind", err)
	}
	if _, err := run.Reflect(context.Background(), Telemetry{Confidence: Float(0)}); err != nil {
		t.Fatalf("Reflect: %v", err)
	}
	if len(rec.bodies) != 1 || rec.bodies[0]["id"] != "t-001" {
		t.Fatalf("bodies = %v", rec.bodies)
	}
	if got := rec.bodies[0]["metadata"].(map[string]any)["confidence"]; got != 0.0 {
		t.Fatalf("a confidence of 0 must be sent, got %v", got)
	}
}

func TestCancelledAndTimedOutCalls(t *testing.T) {
	rec := &recorder{err: context.Canceled}
	c := newTestClient(t, rec, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Explain(ctx, "e")
	if !errors.Is(err, context.Canceled) || err.Error() != cancelledText {
		t.Fatalf("a cancelled call gives %v", err)
	}
	rec.err = context.DeadlineExceeded
	_, err = c.Traces(context.Background(), DefaultTraceLimit)
	var sdkErr *Error
	if !errors.As(err, &sdkErr) || sdkErr.Status != 0 || sdkErr.Message != timeoutText {
		t.Fatalf("a timed-out call gives %v", err)
	}
}

func TestEmptyAndUnreadableAnswers(t *testing.T) {
	rec := &recorder{status: 202}
	c := newTestClient(t, rec, nil)
	ans, err := c.Notify(context.Background(), Notification{AgentName: "bot", Title: "hi"})
	if err != nil || ans == nil || ans.Status != "" {
		t.Fatalf("an empty 202 gives %v, %v", ans, err)
	}
	traces, err := c.Traces(context.Background(), 5)
	if err != nil || traces == nil || len(traces) != 0 {
		t.Fatalf("an empty answer gives %v, %v; want an empty list", traces, err)
	}
	if rec.paths[1] != "/api/traces?limit=5" || rec.headers[1].Get("Content-Type") != "" {
		t.Fatalf("traces sent %s with %v", rec.paths[1], rec.headers[1])
	}

	broken := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(failingReader{}), Request: r}, nil
	})
	c = newTestClient(t, broken, nil)
	_, err = c.Publish(context.Background(), Event{ID: "x"})
	var sdkErr *Error
	if !errors.As(err, &sdkErr) || sdkErr.Message != unreachableText {
		t.Fatalf("a broken body gives %v", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestAPayloadThatCannotBeEncodedIsAnArgumentError(t *testing.T) {
	c := newTestClient(t, &recorder{}, nil)
	_, err := c.Publish(context.Background(), Event{ID: "x", Payload: map[string]any{"f": func() {}}})
	var sdkErr *Error
	if err == nil || errors.As(err, &sdkErr) {
		t.Fatalf("got %v, want an encode error that is not an *Error", err)
	}
}

func TestIdentityAndIds(t *testing.T) {
	if !regexp.MustCompile(`^agentpulse-go/[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(UserAgent) {
		t.Errorf("UserAgent = %q", UserAgent)
	}
	id := newTraceID()
	if !regexp.MustCompile(`^run-[0-9a-f]{12}$`).MatchString(id) || id == newTraceID() {
		t.Errorf("trace id %q", id)
	}
	c := newTestClient(t, &recorder{}, nil)
	if run := c.Run(RunOptions{}); !strings.HasPrefix(run.TraceID(), "run-") || run.LastEventID() != "" {
		t.Errorf("a new run has %q, %q", run.TraceID(), run.LastEventID())
	}
	kinds := StepKinds()
	kinds[0] = "changed"
	if StepKinds()[0] != StepPlan || len(StepKinds()) != 6 {
		t.Errorf("StepKinds can be changed by a caller")
	}
}
