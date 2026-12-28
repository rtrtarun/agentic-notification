// Package agentpulse reports the steps of an AI agent's run to an AgentPulse service, and
// sends plain notifications.
//
// The steps of a run share one trace id, and each step names the step before it as its
// parent, so the Traces screen can draw the run as a timeline (plan, tool call, retry,
// reflect, complete) with durations, tokens and cost.
//
//	c, err := agentpulse.New(agentpulse.Config{BaseURL: url, APIKey: key, AgentName: "researcher"})
//	run := c.Run(agentpulse.RunOptions{})
//	_, _ = run.Plan(ctx, agentpulse.Telemetry{TokensIn: 500, TokensOut: 80, CostUSD: 0.004})
//	err = run.Tool(ctx, "web_search", 1, func(ctx context.Context) error { return search(ctx, q) })
//	_, _ = run.Complete(ctx, agentpulse.Telemetry{})
//
// The SDK decides nothing. It sends severity unchanged and never sets an attention class:
// the service's rules decide. Every call returns an error, as *Error when the service
// answered; the SDK never panics, never retries and never follows a redirect. Each request
// has a time limit (Config.Timeout, default 10 seconds). The API key is sent only in the
// X-API-Key header, only to Config.BaseURL, and is never in an error or a log record.
//
// The package uses the standard library only. It is held to the shared SDK test contract
// in sdk/contract.
package agentpulse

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
	"net/url"
	"strings"
	"time"
)

// Version is the SDK version. It is independent of the service's version.
const Version = "0.1.0"

// UserAgent is sent with every request, so operators can see which SDK and version call
// the service.
const UserAgent = "agentpulse-go/" + Version

// DefaultTimeout is the time limit of one request when Config.Timeout is zero.
const DefaultTimeout = 10 * time.Second

// DefaultSource is the source of each step when Config.Source is empty.
const DefaultSource = "agent"

// DefaultTraceLimit is the usual limit for Traces, the same as the other SDKs' default.
const DefaultTraceLimit = 30

const (
	apiKeyHeader = "X-API-Key"
	jsonType     = "application/json"
	// maxAnswerBytes caps what is read from one answer, so a broken proxy cannot fill memory.
	maxAnswerBytes = 8 << 20
	// maxRefusalBytes caps what is read from a refusal: only its error text is used.
	maxRefusalBytes = 64 << 10
)

// Config holds the options of a Client.
type Config struct {
	// BaseURL is the service address, for example https://agentpulse.example.com.
	// It must start with http:// or https://. A trailing slash is removed.
	BaseURL string
	// APIKey is sent in X-API-Key. It is required and is never logged.
	APIKey string
	// AgentName is reported with every step.
	AgentName string
	// Source is where the steps come from. Empty means DefaultSource ("agent").
	Source string
	// Timeout is the time limit of one request. Zero means DefaultTimeout.
	Timeout time.Duration
	// HTTPClient is an optional client, for example with a custom transport. The SDK uses
	// a copy of it that does not follow redirects. Nil means a new client of the SDK's own;
	// the SDK never uses http.DefaultClient.
	HTTPClient *http.Client
	// Logger, when set, gets one warning for each failed call. Nil means no logging.
	Logger *slog.Logger
}

// Client is a connection to an AgentPulse service. It is safe for concurrent use.
type Client struct {
	baseURL   string
	apiKey    string
	agentName string
	source    string
	timeout   time.Duration
	http      *http.Client
	logger    *slog.Logger
	now       func() time.Time
}

// New checks the configuration and returns a client.
func New(cfg Config) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return nil, errors.New("agentpulse: BaseURL must start with http:// or https://")
	}
	if _, err := url.Parse(base); err != nil {
		return nil, errors.New("agentpulse: BaseURL is not a valid address")
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("agentpulse: APIKey is required")
	}
	if cfg.Timeout < 0 {
		return nil, errors.New("agentpulse: Timeout must not be negative")
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	source := cfg.Source
	if source == "" {
		source = DefaultSource
	}
	var hc http.Client
	if cfg.HTTPClient != nil {
		hc = *cfg.HTTPClient
	} else {
		hc = http.Client{Timeout: timeout}
	}
	// Redirects are not followed, so the key never goes to an address other than BaseURL.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{
		baseURL:   base,
		apiKey:    cfg.APIKey,
		agentName: cfg.AgentName,
		source:    source,
		timeout:   timeout,
		http:      &hc,
		logger:    cfg.Logger,
		now:       time.Now,
	}, nil
}

// Event is one event as the service reads it. Run builds these for you; Publish sends one
// as it is. Empty fields are left out of the request.
type Event struct {
	ID            string         `json:"id,omitempty"`
	Source        string         `json:"source,omitempty"`
	EventType     string         `json:"eventType,omitempty"`
	TraceID       string         `json:"traceId,omitempty"`
	ParentEventID string         `json:"parentEventId,omitempty"`
	AgentName     string         `json:"agentName,omitempty"`
	Repository    string         `json:"repository,omitempty"`
	Severity      string         `json:"severity,omitempty"`
	Payload       map[string]any `json:"payload,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// DecisionState is what the service decided for an event.
type DecisionState struct {
	Status       string  `json:"status"`
	Reason       string  `json:"reason"`
	MatchedRule  string  `json:"matchedRule"`
	ModelVersion string  `json:"modelVersion"`
	Confidence   float64 `json:"confidence"`
}

// Answer is the service's answer to a step, a published event or a notification.
// Status is "accepted" or "duplicate".
type Answer struct {
	Status         string         `json:"status"`
	EventID        string         `json:"eventId"`
	TraceID        string         `json:"traceId"`
	AttentionClass string         `json:"attentionClass"`
	DecisionState  *DecisionState `json:"decisionState,omitempty"`
}

// TraceSummary is one run without its steps, as Traces lists it.
type TraceSummary struct {
	TraceID    string    `json:"traceId"`
	AgentName  string    `json:"agentName"`
	StartedAt  time.Time `json:"startedAt"`
	EndedAt    time.Time `json:"endedAt"`
	DurationMs int64     `json:"durationMs"`
	Steps      int       `json:"steps"`
	Retries    int       `json:"retries"`
	Failures   int       `json:"failures"`
	TokensIn   int       `json:"tokensIn"`
	TokensOut  int       `json:"tokensOut"`
	CostUSD    float64   `json:"costUsd"`
	// WorstClass is the most serious attention class of any step.
	WorstClass string `json:"worstClass"`
	Status     string `json:"status"`
}

// TraceStep is one step of a run, with the decision made for it.
type TraceStep struct {
	EventID        string    `json:"eventId"`
	ParentEventID  string    `json:"parentEventId"`
	EventType      string    `json:"eventType"`
	StepKind       string    `json:"stepKind"`
	ToolName       string    `json:"toolName"`
	Attempt        int       `json:"attempt"`
	DurationMs     int64     `json:"durationMs"`
	TokensIn       int       `json:"tokensIn"`
	TokensOut      int       `json:"tokensOut"`
	CostUSD        float64   `json:"costUsd"`
	Confidence     *float64  `json:"confidence,omitempty"`
	AttentionClass string    `json:"attentionClass"`
	DecisionStatus string    `json:"decisionStatus"`
	DecisionReason string    `json:"decisionReason"`
	Depth          int       `json:"depth"`
	At             time.Time `json:"at"`
}

// Trace is one run with its steps in the order they happened.
type Trace struct {
	TraceSummary
	StepList []TraceStep `json:"stepList"`
}

// Explanation says why an event was handled the way it was.
type Explanation struct {
	EventID     string `json:"eventId"`
	Explanation string `json:"explanation"`
	Model       string `json:"model"`
	Source      string `json:"source"`
}

// Notification is one plain notification for POST /notify. The recipient lists are
// optional; the service checks them. There is no SMS field: the service takes SMS numbers
// only from its own settings.
type Notification struct {
	AgentName        string
	Title            string
	Message          string
	EmailRecipients  []string
	SlackWebhookURLs []string
	TeamsWebhookURLs []string
}

// Publish sends one event as it is. Run is usually what you want.
func (c *Client) Publish(ctx context.Context, evt Event) (*Answer, error) {
	var answer Answer
	if err := c.do(ctx, "publish", http.MethodPost, "/api/events", evt, &answer); err != nil {
		return nil, err
	}
	return &answer, nil
}

// Notify sends one notification through POST /notify. The answer's Status is "accepted".
func (c *Client) Notify(ctx context.Context, n Notification) (*Answer, error) {
	body := struct {
		Agent struct {
			Name string `json:"name"`
		} `json:"agent"`
		Title            string   `json:"title"`
		Message          string   `json:"message"`
		EmailRecipients  []string `json:"emailRecipients,omitempty"`
		SlackWebhookURLs []string `json:"slackWebhookUrls,omitempty"`
		TeamsWebhookURLs []string `json:"teamsWebhookUrls,omitempty"`
	}{
		Title:            n.Title,
		Message:          n.Message,
		EmailRecipients:  n.EmailRecipients,
		SlackWebhookURLs: n.SlackWebhookURLs,
		TeamsWebhookURLs: n.TeamsWebhookURLs,
	}
	body.Agent.Name = n.AgentName
	var answer Answer
	if err := c.do(ctx, "notify", http.MethodPost, "/notify", body, &answer); err != nil {
		return nil, err
	}
	return &answer, nil
}

// Traces returns at most limit recent runs with their totals and status, most recently
// active first. The limit is sent as given; the service checks it. DefaultTraceLimit is the
// usual value.
func (c *Client) Traces(ctx context.Context, limit int) ([]TraceSummary, error) {
	var answer struct {
		Traces []TraceSummary `json:"traces"`
	}
	if err := c.do(ctx, "traces", http.MethodGet, fmt.Sprintf("/api/traces?limit=%d", limit), nil, &answer); err != nil {
		return nil, err
	}
	if answer.Traces == nil {
		answer.Traces = []TraceSummary{}
	}
	return answer.Traces, nil
}

// Trace returns one run with its ordered steps and the decision made for each.
func (c *Client) Trace(ctx context.Context, traceID string) (*Trace, error) {
	var answer Trace
	if err := c.do(ctx, "trace", http.MethodGet, "/api/traces/"+url.PathEscape(traceID), nil, &answer); err != nil {
		return nil, err
	}
	return &answer, nil
}

// Explain says why an event was handled the way it was.
func (c *Client) Explain(ctx context.Context, eventID string) (*Explanation, error) {
	var answer Explanation
	if err := c.do(ctx, "explain", http.MethodGet, "/api/explain/"+url.PathEscape(eventID), nil, &answer); err != nil {
		return nil, err
	}
	return &answer, nil
}

// do sends one request and decodes a 2xx answer into out. Every failure is an *Error,
// which is also logged when a logger is set.
func (c *Client) do(ctx context.Context, call, method, path string, body, out any) error {
	err := c.send(ctx, method, path, body, out)
	if err != nil {
		var sdkErr *Error
		if c.logger != nil && errors.As(err, &sdkErr) {
			// Stable keys; the call name, not the path, so no id or key reaches the log.
			c.logger.WarnContext(ctx, "agentpulse call failed", "call", call, "status", sdkErr.Status, "error", sdkErr.Message)
		}
	}
	return err
}

func (c *Client) send(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("agentpulse: encode the request body: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("agentpulse: build the request: %w", err)
	}
	req.Header.Set(apiKeyHeader, c.apiKey)
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", jsonType)
	if body != nil {
		req.Header.Set("Content-Type", jsonType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxRefusalBytes))
		return refusal(resp.StatusCode, resp.Header, raw)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes))
	if err != nil {
		return transportError(err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &Error{Message: notJSONText, cause: err}
	}
	return nil
}

// transportError maps a failed request to an *Error without a status. A timeout says "did
// not answer in time", a cancelled context says so, and anything else says "could not be
// reached". The text never contains the address or the key.
func transportError(err error) *Error {
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()):
		return &Error{Message: timeoutText, cause: err}
	case errors.Is(err, context.Canceled):
		return &Error{Message: cancelledText, cause: err}
	default:
		return &Error{Message: unreachableText, cause: err}
	}
}
