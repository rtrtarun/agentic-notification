package agentpulse_test

// The Go runner of the SDK test contract (sdk/contract/*.json). The format is described in
// sdk/contract/README.md; the Python runner (sdk/python/test_contract.py) is the reference.
//
//   - Fake-mode files run against an httptest server that records each request and answers
//     as the file says. No network leaves the machine.
//   - Live-mode files ("mode": "live") run against a real service, only when SDK_LIVE_URL is
//     set; sdk/contract/start-service.sh sets it (and SDK_LIVE_KEY). Otherwise they are skipped.
//
// The Go SDK always returns errors. A case with raiseErrors: false is read as "the caller
// ignores the error": a failed call must then return a nil result, and the chain goes on.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	agentpulse "github.com/rtrtarun/agentic-notification/sdk/go"
)

const (
	contractDir    = "../contract"
	fakeKey        = "sdk-contract-key"
	liveURLEnv     = "SDK_LIVE_URL"
	liveKeyEnv     = "SDK_LIVE_KEY"
	defaultLiveKey = "sdk-live-key"
)

// telemetryArgs are the neutral telemetry argument names.
var telemetryArgs = []string{"toolName", "attempt", "durationMs", "tokensIn", "tokensOut", "costUsd", "confidence"}

// stepArgs are the arguments each step may have, so a misspelt argument fails the file.
var stepArgs = map[string][]string{
	"run.start":         {"traceId", "repository"},
	"run.plan":          telemetryArgs,
	"run.reflect":       telemetryArgs,
	"run.complete":      telemetryArgs,
	"run.retry":         telemetryArgs,
	"run.needsApproval": append([]string{"what"}, telemetryArgs...),
	"run.event":         append([]string{"eventType", "stepKind", "severity", "payload"}, telemetryArgs...),
	"run.tool":          append([]string{"outcome", "errorMessage"}, telemetryArgs...),
	"publish":           {"event"},
	"traces":            {"limit"},
	"trace":             {"traceId"},
	"explain":           {"eventId"},
	"notify":            {"agentName", "title", "message", "emailRecipients", "slackWebhookUrls", "teamsWebhookUrls"},
}

var clientOptions = []string{"agentName", "source", "timeoutMs", "raiseErrors", "apiKey"}

type contractFile struct {
	Name  string         `json:"name"`
	Mode  string         `json:"mode"`
	Cases []contractCase `json:"cases"`
}

type contractCase struct {
	Name   string            `json:"name"`
	Client map[string]any    `json:"client"`
	Server []json.RawMessage `json:"server"`
	Steps  []struct {
		Call string         `json:"call"`
		Args map[string]any `json:"args"`
	} `json:"steps"`
	Expect map[string]json.RawMessage `json:"expect"`
}

type answer struct {
	Status  int               `json:"status"`
	Body    json.RawMessage   `json:"body"`
	RawBody *string           `json:"rawBody"`
	Headers map[string]string `json:"headers"`
	DelayMs int               `json:"delayMs"`
}

type expectedRequest struct {
	Method  *string          `json:"method"`
	Path    *string          `json:"path"`
	Headers map[string]any   `json:"headers"`
	JSON    *json.RawMessage `json:"json"`
	Absent  []string         `json:"absent"`
}

type expectedError struct {
	Status          *json.RawMessage `json:"status"`
	RetryAfter      *json.RawMessage `json:"retryAfter"`
	MessageContains *string          `json:"messageContains"`
	Message         any              `json:"message"`
}

// toolFailure is the agent's own error inside a timed tool call (outcome: "error").
type toolFailure struct{ msg string }

func (e *toolFailure) Error() string { return e.msg }

// --- the fake server ---------------------------------------------------------------------

type recorded struct {
	method  string
	path    string
	headers http.Header
	body    []byte
}

type fakeServer struct {
	*httptest.Server
	answers  []answer
	mu       sync.Mutex
	requests []recorded
	stop     chan struct{}
}

func newFakeServer(t *testing.T, answers []answer) *fakeServer {
	t.Helper()
	f := &fakeServer{answers: answers, stop: make(chan struct{})}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		close(f.stop)
		f.Close()
	})
	return f
}

func (f *fakeServer) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	index := len(f.requests)
	if index >= len(f.answers) {
		index = len(f.answers) - 1
	}
	f.requests = append(f.requests, recorded{method: r.Method, path: r.URL.RequestURI(), headers: r.Header.Clone(), body: body})
	f.mu.Unlock()
	a := f.answers[index]
	if a.DelayMs > 0 {
		select {
		case <-time.After(time.Duration(a.DelayMs) * time.Millisecond):
		case <-r.Context().Done():
			return
		case <-f.stop:
			return
		}
	}
	var out []byte
	switch {
	case a.RawBody != nil:
		out = []byte(*a.RawBody)
	case len(a.Body) > 0:
		out = a.Body
	}
	hasType := false
	for name, value := range a.Headers {
		w.Header().Set(name, value)
		if strings.EqualFold(name, "Content-Type") {
			hasType = true
		}
	}
	if len(a.Body) > 0 && a.RawBody == nil && !hasType {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(a.Status)
	_, _ = w.Write(out)
}

func (f *fakeServer) seen() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recorded(nil), f.requests...)
}

// closedURL returns an address where nothing listens: a port taken and released at once.
func closedURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("take a free port: %v", err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return "http://" + addr
}

// --- matching ------------------------------------------------------------------------------

// missing marks a key that is not present.
type missingValue struct{}

var missing = missingValue{}

// match is the contract's subset match with its matchers. It returns the differences.
func match(expected, actual any, where string) []string {
	if s, ok := expected.(string); ok && strings.HasPrefix(s, "$") {
		switch {
		case s == "$any":
			if actual == missing {
				return []string{where + ": missing"}
			}
			return nil
		case s == "$number":
			if _, ok := actual.(float64); !ok {
				return []string{fmt.Sprintf("%s: %v is not a number", where, actual)}
			}
			return nil
		case strings.HasPrefix(s, "$regex:"):
			str, ok := actual.(string)
			if !ok || !regexp.MustCompile(strings.TrimPrefix(s, "$regex:")).MatchString(str) {
				return []string{fmt.Sprintf("%s: %v does not match %s", where, actual, s)}
			}
			return nil
		default:
			panic("unknown matcher " + s + " at " + where)
		}
	}
	if actual == missing {
		return []string{where + ": missing"}
	}
	switch want := expected.(type) {
	case map[string]any:
		got, ok := actual.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s: %v is not an object", where, actual)}
		}
		var problems []string
		for key, value := range want {
			v, present := got[key]
			if !present {
				problems = append(problems, match(value, missing, where+"."+key)...)
				continue
			}
			problems = append(problems, match(value, v, where+"."+key)...)
		}
		return problems
	case []any:
		got, ok := actual.([]any)
		if !ok || len(got) != len(want) {
			return []string{fmt.Sprintf("%s: %v is not a list of %d", where, actual, len(want))}
		}
		var problems []string
		for i := range want {
			problems = append(problems, match(want[i], got[i], fmt.Sprintf("%s[%d]", where, i))...)
		}
		return problems
	}
	if !reflect.DeepEqual(expected, actual) {
		return []string{fmt.Sprintf("%s: %v (%T) != %v (%T)", where, actual, actual, expected, expected)}
	}
	return nil
}

// lookup returns the value at a dotted path such as metadata.tool_name, or missing.
func lookup(document any, dotted string) any {
	value := document
	for _, part := range strings.Split(dotted, ".") {
		m, ok := value.(map[string]any)
		if !ok {
			return missing
		}
		v, present := m[part]
		if !present {
			return missing
		}
		value = v
	}
	return value
}

// generic turns a Go value into the JSON shape (maps, slices, float64) that match reads.
func generic(t *testing.T, value any) any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode the result: %v", err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode the result: %v", err)
	}
	return out
}

func decode(t *testing.T, raw json.RawMessage, out any) {
	t.Helper()
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("contract file error: %v", err)
	}
}

// --- driving the SDK -----------------------------------------------------------------------

type driver struct {
	client *agentpulse.Client
	run    *agentpulse.Run
}

func intArg(args map[string]any, key string) int {
	if v, ok := args[key].(float64); ok {
		return int(v)
	}
	return 0
}

func stringArg(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return s
}

func stringsArg(args map[string]any, key string) []string {
	list, _ := args[key].([]any)
	var out []string
	for _, v := range list {
		out = append(out, v.(string))
	}
	return out
}

func telemetry(args map[string]any) agentpulse.Telemetry {
	t := agentpulse.Telemetry{
		ToolName:   stringArg(args, "toolName"),
		Attempt:    intArg(args, "attempt"),
		DurationMs: int64(intArg(args, "durationMs")),
		TokensIn:   intArg(args, "tokensIn"),
		TokensOut:  intArg(args, "tokensOut"),
	}
	if v, ok := args["costUsd"].(float64); ok {
		t.CostUSD = v
	}
	if v, ok := args["confidence"].(float64); ok {
		t.Confidence = agentpulse.Float(v)
	}
	return t
}

// call runs one step. It returns the SDK's result (as any, so a typed nil stays nil after
// encoding) and the SDK's error.
func (d *driver) call(t *testing.T, ctx context.Context, name string, args map[string]any) (any, error) {
	t.Helper()
	allowed, known := stepArgs[name]
	if !known {
		t.Fatalf("contract file error: unknown step %s", name)
	}
	for key := range args {
		if !contains(allowed, key) {
			t.Fatalf("contract file error: %s does not take %s", name, key)
		}
	}
	if name == "run.start" {
		d.run = d.client.Run(agentpulse.RunOptions{TraceID: stringArg(args, "traceId"), Repository: stringArg(args, "repository")})
		return nil, nil
	}
	if strings.HasPrefix(name, "run.") && d.run == nil {
		d.run = d.client.Run(agentpulse.RunOptions{})
	}
	tel := telemetry(args)
	switch name {
	case "run.plan":
		return d.run.Plan(ctx, tel)
	case "run.reflect":
		return d.run.Reflect(ctx, tel)
	case "run.complete":
		return d.run.Complete(ctx, tel)
	case "run.retry":
		return d.run.Retry(ctx, tel.Attempt, tel)
	case "run.needsApproval":
		return d.run.NeedsApproval(ctx, stringArg(args, "what"), tel)
	case "run.event":
		payload, _ := args["payload"].(map[string]any)
		return d.run.Event(ctx, agentpulse.Step{
			EventType: stringArg(args, "eventType"), StepKind: stringArg(args, "stepKind"),
			Severity: stringArg(args, "severity"), Payload: payload, Telemetry: tel,
		})
	case "run.tool":
		return d.tool(t, ctx, args, tel)
	case "publish":
		raw, _ := json.Marshal(args["event"])
		var evt agentpulse.Event
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&evt); err != nil {
			t.Fatalf("contract file error: publish event: %v", err)
		}
		return d.client.Publish(ctx, evt)
	case "traces":
		limit := agentpulse.DefaultTraceLimit
		if _, given := args["limit"]; given {
			limit = intArg(args, "limit")
		}
		return d.client.Traces(ctx, limit)
	case "trace":
		return d.client.Trace(ctx, stringArg(args, "traceId"))
	case "explain":
		return d.client.Explain(ctx, stringArg(args, "eventId"))
	case "notify":
		return d.client.Notify(ctx, agentpulse.Notification{
			AgentName: stringArg(args, "agentName"), Title: stringArg(args, "title"), Message: stringArg(args, "message"),
			EmailRecipients:  stringsArg(args, "emailRecipients"),
			SlackWebhookURLs: stringsArg(args, "slackWebhookUrls"),
			TeamsWebhookURLs: stringsArg(args, "teamsWebhookUrls"),
		})
	}
	t.Fatalf("contract file error: unmapped step %s", name)
	return nil, nil
}

func (d *driver) tool(t *testing.T, ctx context.Context, args map[string]any, tel agentpulse.Telemetry) (any, error) {
	t.Helper()
	outcome := stringArg(args, "outcome")
	if outcome == "" {
		outcome = "ok"
	}
	if outcome != "ok" && outcome != "error" {
		t.Fatalf("contract file error: outcome must be ok or error")
	}
	var agentErr error
	if outcome == "error" {
		agentErr = &toolFailure{msg: stringArg(args, "errorMessage")}
	}
	published, toolErr := d.run.TimeTool(ctx, tel, func(context.Context) error { return agentErr })
	// The SDK gives the agent's own error back unchanged.
	if toolErr != agentErr {
		t.Fatalf("TimeTool changed the agent's error: got %v, want %v", toolErr, agentErr)
	}
	return published.Answer, published.Err
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// --- one case ------------------------------------------------------------------------------

// lockedBuffer collects the SDK's log records for the key check.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func runCase(t *testing.T, c contractCase, live bool) {
	for key := range c.Client {
		if !contains(clientOptions, key) {
			t.Fatalf("contract file error: unknown client option %s", key)
		}
	}
	raiseErrors, _ := c.Client["raiseErrors"].(bool)
	_, wantError := c.Expect["error"]
	if wantError && !raiseErrors {
		t.Fatalf("contract file error: expect.error needs raiseErrors")
	}
	var refusedLocally bool
	if raw, ok := c.Expect["refusedLocally"]; ok {
		decode(t, raw, &refusedLocally)
	}

	var server *fakeServer
	var baseURL, key string
	if live {
		if c.Server != nil {
			t.Fatalf("contract file error: a live case has no server")
		}
		if _, ok := c.Expect["requests"]; ok {
			t.Fatalf("contract file error: a live case cannot check requests")
		}
		baseURL = os.Getenv(liveURLEnv)
		key = os.Getenv(liveKeyEnv)
		if key == "" {
			key = defaultLiveKey
		}
	} else {
		key = fakeKey
		if len(c.Server) == 1 && string(c.Server[0]) == `"closed"` {
			baseURL = closedURL(t)
		} else {
			answers := make([]answer, len(c.Server))
			for i, raw := range c.Server {
				if string(raw) == `"closed"` {
					t.Fatalf(`contract file error: "closed" must be the only answer`)
				}
				decode(t, raw, &answers[i])
			}
			server = newFakeServer(t, answers)
			baseURL = server.URL
		}
	}
	if k, ok := c.Client["apiKey"].(string); ok {
		key = k
	}

	logs := &lockedBuffer{}
	cfg := agentpulse.Config{
		BaseURL: baseURL, APIKey: key,
		AgentName: stringArg(c.Client, "agentName"), Source: stringArg(c.Client, "source"),
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	if ms, ok := c.Client["timeoutMs"].(float64); ok {
		cfg.Timeout = time.Duration(ms) * time.Millisecond
	}
	client, err := agentpulse.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	d := &driver{client: client}
	ctx := context.Background()
	var result any
	var lastSDKErr *agentpulse.Error
	var errorTexts []string
	refused := false
	started := time.Now()
	for i, step := range c.Steps {
		last := i == len(c.Steps)-1
		res, err := d.call(t, ctx, step.Call, step.Args)
		result = res
		if err == nil {
			continue
		}
		errorTexts = append(errorTexts, err.Error())
		var sdkErr *agentpulse.Error
		switch {
		case errors.As(err, &sdkErr):
			// A failed call returns no result, so a caller that ignores the error sees nothing.
			if g := generic(t, res); g != nil {
				t.Fatalf("step %d (%s) failed but returned %v", i, step.Call, g)
			}
			if last {
				lastSDKErr = sdkErr
			}
		case errors.Is(err, agentpulse.ErrUnknownStepKind) && last && refusedLocally:
			refused = true
		default:
			t.Fatalf("step %d (%s) failed with an error that is not an SDK error: %v", i, step.Call, err)
		}
	}
	elapsed := time.Since(started)

	switch {
	case refusedLocally:
		if !refused {
			t.Fatalf("the last step was expected to be refused before sending")
		}
	case wantError:
		if lastSDKErr == nil {
			t.Fatalf("the last step was expected to fail, but it returned %v", generic(t, result))
		}
		checkError(t, c.Expect["error"], lastSDKErr)
	default:
		if raiseErrors && lastSDKErr != nil {
			t.Fatalf("the last step failed: %v", lastSDKErr)
		}
		if raw, ok := c.Expect["result"]; ok {
			var want any
			decode(t, raw, &want)
			got := generic(t, result)
			if want == nil {
				if got != nil {
					t.Fatalf("result: got %v, want nothing", got)
				}
			} else if problems := match(want, got, "result"); len(problems) > 0 {
				t.Fatalf("result %v: %v", got, problems)
			}
		}
	}

	if raw, ok := c.Expect["maxDurationMs"]; ok {
		var limit float64
		decode(t, raw, &limit)
		if elapsed > time.Duration(limit)*time.Millisecond {
			t.Fatalf("the case took %v, more than %v ms", elapsed, limit)
		}
	}

	if raw, ok := c.Expect["requests"]; ok && server != nil {
		var want []expectedRequest
		decode(t, raw, &want)
		got := server.seen()
		if len(got) != len(want) {
			var seen []string
			for _, r := range got {
				seen = append(seen, r.method+" "+r.path)
			}
			t.Fatalf("got %d requests %v, want %d", len(got), seen, len(want))
		}
		for i := range want {
			checkRequest(t, i, want[i], got[i])
		}
	}

	// The key is never in an error or in a log record the SDK writes.
	for _, text := range errorTexts {
		if strings.Contains(text, key) {
			t.Fatalf("an error contains the API key: %q", text)
		}
	}
	if strings.Contains(logs.String(), key) {
		t.Fatalf("a log record contains the API key")
	}
}

func checkError(t *testing.T, raw json.RawMessage, got *agentpulse.Error) {
	t.Helper()
	var want expectedError
	decode(t, raw, &want)
	if want.Status != nil {
		var status *int
		decode(t, *want.Status, &status)
		wantStatus := 0
		if status != nil {
			wantStatus = *status
		}
		if got.Status != wantStatus {
			t.Fatalf("error status: got %d, want %v (message %q)", got.Status, status, got.Message)
		}
	}
	if want.RetryAfter != nil {
		var seconds *int
		decode(t, *want.RetryAfter, &seconds)
		var wantWait time.Duration
		if seconds != nil {
			wantWait = time.Duration(*seconds) * time.Second
		}
		if got.RetryAfter != wantWait {
			t.Fatalf("error retryAfter: got %v, want %v", got.RetryAfter, wantWait)
		}
	}
	if want.MessageContains != nil && !strings.Contains(got.Error(), *want.MessageContains) {
		t.Fatalf("error message %q does not contain %q", got.Error(), *want.MessageContains)
	}
	if want.Message != nil {
		if problems := match(want.Message, got.Error(), "error.message"); len(problems) > 0 {
			t.Fatalf("%v", problems)
		}
	}
}

func checkRequest(t *testing.T, index int, want expectedRequest, got recorded) {
	t.Helper()
	where := fmt.Sprintf("request %d", index)
	if want.Method != nil && got.method != *want.Method {
		t.Fatalf("%s method: got %s, want %s", where, got.method, *want.Method)
	}
	if want.Path != nil && got.path != *want.Path {
		t.Fatalf("%s path: got %s, want %s", where, got.path, *want.Path)
	}
	for name, value := range want.Headers {
		var actual any = missing
		if values := got.headers.Values(name); len(values) > 0 {
			actual = values[0]
		}
		if problems := match(value, actual, where+" header "+name); len(problems) > 0 {
			t.Fatalf("%v", problems)
		}
	}
	var body any
	if len(got.body) > 0 {
		if err := json.Unmarshal(got.body, &body); err != nil {
			t.Fatalf("%s body is not JSON: %v", where, err)
		}
	}
	if want.JSON != nil {
		var wantBody any
		decode(t, *want.JSON, &wantBody)
		if wantBody == nil {
			if len(got.body) != 0 {
				t.Fatalf("%s should have no body, got %s", where, got.body)
			}
		} else {
			actual := body
			if actual == nil {
				actual = missing
			}
			if problems := match(wantBody, actual, where+" body"); len(problems) > 0 {
				t.Fatalf("%v (body %s)", problems, got.body)
			}
		}
	}
	for _, dotted := range want.Absent {
		if lookup(body, dotted) != missing {
			t.Fatalf("%s body should not have %s (body %s)", where, dotted, got.body)
		}
	}
}

// --- one test per case ---------------------------------------------------------------------

func loadContract(t *testing.T) map[string]contractFile {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(contractDir, "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no contract files in %s (%v)", contractDir, err)
	}
	sort.Strings(paths)
	files := map[string]contractFile{}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var f contractFile
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if f.Mode == "" {
			f.Mode = "fake"
		}
		if f.Mode != "fake" && f.Mode != "live" {
			t.Fatalf("%s: mode must be fake or live", path)
		}
		files[strings.TrimSuffix(filepath.Base(path), ".json")] = f
	}
	return files
}

func sortedNames(files map[string]contractFile) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// TestContract runs every fake-mode case of every contract file against a fake server.
func TestContract(t *testing.T) {
	files := loadContract(t)
	cases := 0
	for _, name := range sortedNames(files) {
		f := files[name]
		if f.Mode != "fake" {
			continue
		}
		for i, c := range f.Cases {
			c := c
			cases++
			t.Run(fmt.Sprintf("%s/%02d_%s", name, i+1, c.Name), func(t *testing.T) {
				t.Parallel()
				runCase(t, c, false)
			})
		}
	}
	if cases == 0 {
		t.Fatalf("no fake-mode cases in %s", contractDir)
	}
}

// TestContractLive runs every live-mode case, in file order, against the service at
// SDK_LIVE_URL. Run it with sdk/contract/start-service.sh.
func TestContractLive(t *testing.T) {
	if os.Getenv(liveURLEnv) == "" {
		t.Skipf("set %s (sdk/contract/start-service.sh does) to run the live file", liveURLEnv)
	}
	files := loadContract(t)
	ran := 0
	for _, name := range sortedNames(files) {
		f := files[name]
		if f.Mode != "live" {
			continue
		}
		for i, c := range f.Cases {
			c := c
			ran++
			t.Run(fmt.Sprintf("%s/%02d_%s", name, i+1, c.Name), func(t *testing.T) {
				runCase(t, c, true)
			})
		}
	}
	if ran == 0 {
		t.Fatalf("no live-mode cases in %s", contractDir)
	}
}

// TestMatch proves the matcher itself, so a broken matcher cannot pass every file.
func TestMatch(t *testing.T) {
	obj := map[string]any{"a": 1.0, "b": "run-abc", "c": []any{map[string]any{"d": true}}}
	good := []any{
		map[string]any{"a": 1.0},
		map[string]any{"b": "$regex:^run-"},
		map[string]any{"a": "$number", "b": "$any"},
		map[string]any{"c": []any{map[string]any{"d": true}}},
	}
	for _, want := range good {
		if problems := match(want, obj, "$"); len(problems) > 0 {
			t.Errorf("match(%v) = %v, want no problems", want, problems)
		}
	}
	bad := []any{
		map[string]any{"a": 2.0},
		map[string]any{"a": true},
		map[string]any{"x": "$any"},
		map[string]any{"b": "$number"},
		map[string]any{"b": "$regex:^x"},
		map[string]any{"c": []any{}},
		map[string]any{"c": []any{map[string]any{"d": false}}},
		map[string]any{"a": map[string]any{}},
	}
	for _, want := range bad {
		if problems := match(want, obj, "$"); len(problems) == 0 {
			t.Errorf("match(%v) found no problem", want)
		}
	}
	if lookup(obj, "c.d") != missing || lookup(obj, "a") != 1.0 {
		t.Errorf("lookup is wrong")
	}
}
