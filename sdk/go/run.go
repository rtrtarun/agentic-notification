package agentpulse

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
)

// The step kinds the platform understands. They go in metadata.step_kind.
const (
	StepPlan          = "plan"
	StepToolCall      = "tool_call"
	StepRetry         = "retry"
	StepReflect       = "reflect"
	StepHumanApproval = "human_approval"
	StepComplete      = "complete"
)

// StepKinds returns every step kind the platform understands, in timeline order.
func StepKinds() []string {
	return []string{StepPlan, StepToolCall, StepRetry, StepReflect, StepHumanApproval, StepComplete}
}

// The event types of the named steps.
const (
	eventPlan      = "agent.plan"
	eventRetry     = "agent.retry"
	eventReflect   = "agent.reflect"
	eventApproval  = "agent.approval.requested"
	eventComplete  = "agent.complete"
	eventFailed    = "agent.failed"
	eventTool      = "tool.call"
	eventToolFail  = "tool.call.failed"
	traceIDPrefix  = "run-"
	traceIDBytes   = 6 // 12 hexadecimal digits
	defaultAttempt = 1
	toolFailedText = "the tool call failed"
)

// Telemetry is what the platform reads from a step. It is sent in the event's metadata as
// tool_name, attempt, duration_ms, tokens_in, tokens_out, cost_usd, confidence and error.
// A zero value is left out. Confidence is a pointer because 0 is a real confidence: use
// Float to set it.
type Telemetry struct {
	ToolName   string
	Attempt    int
	DurationMs int64
	TokensIn   int
	TokensOut  int
	CostUSD    float64
	// Confidence is between 0 and 1. Nil leaves it out.
	Confidence *float64
	// Error is the error text of a failed step. It is cut to 300 characters.
	Error string
}

// Float returns a pointer to v, for Telemetry.Confidence.
func Float(v float64) *float64 { return &v }

// metadata returns the telemetry as metadata keys, leaving out each zero value.
func (t Telemetry) metadata(stepKind string) map[string]any {
	m := map[string]any{}
	if stepKind != "" {
		m["step_kind"] = stepKind
	}
	if t.ToolName != "" {
		m["tool_name"] = t.ToolName
	}
	if t.Attempt != 0 {
		m["attempt"] = t.Attempt
	}
	if t.DurationMs != 0 {
		m["duration_ms"] = t.DurationMs
	}
	if t.TokensIn != 0 {
		m["tokens_in"] = t.TokensIn
	}
	if t.TokensOut != 0 {
		m["tokens_out"] = t.TokensOut
	}
	if t.CostUSD != 0 {
		m["cost_usd"] = t.CostUSD
	}
	if t.Confidence != nil {
		m["confidence"] = *t.Confidence
	}
	if t.Error != "" {
		m["error"] = cut(t.Error)
	}
	return m
}

// Step is one step of a run, for Run.Event.
type Step struct {
	// EventType is the event type, for example agent.plan or agent.incident.
	EventType string
	// StepKind is one of StepKinds, or empty for a step without a kind.
	StepKind string
	// Severity is sent unchanged. It is only data for the service's rules: it never makes
	// an event critical.
	Severity string
	// Payload is sent unchanged. An empty payload is left out.
	Payload map[string]any
	Telemetry

	// timed is set by TimeTool: duration_ms is then sent even when it is 0.
	timed bool
}

// RunOptions are the options of a run.
type RunOptions struct {
	// TraceID is the run's id. Empty means run- and 12 random hexadecimal digits.
	TraceID string
	// Repository is sent with every step when set.
	Repository string
}

// Run is one run of an agent. Its steps are chained: each names the step before it as its
// parent. A Run is safe for concurrent use; concurrent steps chain in call order.
type Run struct {
	client     *Client
	traceID    string
	repository string

	mu          sync.Mutex
	sequence    int
	lastEventID string
	finished    bool
}

// Run starts a run. Nothing is sent until the first step.
func (c *Client) Run(opts RunOptions) *Run {
	traceID := opts.TraceID
	if traceID == "" {
		traceID = newTraceID()
	}
	return &Run{client: c, traceID: traceID, repository: opts.Repository}
}

// newTraceID returns run- and 12 hexadecimal digits.
func newTraceID() string {
	b := make([]byte, traceIDBytes)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand does not fail on supported platforms; a fixed id still keeps the run usable.
		return traceIDPrefix + "000000000000"
	}
	return traceIDPrefix + hex.EncodeToString(b)
}

// TraceID returns the run's id.
func (r *Run) TraceID() string { return r.traceID }

// LastEventID returns the id of the last step, sent or not, or "" before the first step.
func (r *Run) LastEventID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastEventID
}

// Event publishes one step, chained to the step before it. It returns the service's
// answer (with the attention class and decision), or an error. An unknown step kind
// returns ErrUnknownStepKind before anything is sent. The chain continues after a step
// that could not be sent: the next step still names it as its parent.
func (r *Run) Event(ctx context.Context, step Step) (*Answer, error) {
	if step.StepKind != "" && !knownStepKind(step.StepKind) {
		return nil, fmt.Errorf("%w: %q", ErrUnknownStepKind, step.StepKind)
	}
	evt := r.next(step)
	return r.client.Publish(ctx, evt)
}

// next gives the step its id and parent under the lock, so concurrent steps chain in call
// order. The step counts as the last one whether or not it is then sent.
func (r *Run) next(step Step) Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sequence++
	evt := Event{
		ID:            fmt.Sprintf("%s-%03d", r.traceID, r.sequence),
		Source:        r.client.source,
		EventType:     step.EventType,
		TraceID:       r.traceID,
		ParentEventID: r.lastEventID,
		AgentName:     r.client.agentName,
		Repository:    r.repository,
		Severity:      step.Severity,
		Payload:       step.Payload,
		Metadata:      step.Telemetry.metadata(step.StepKind),
	}
	if step.timed {
		evt.Metadata["duration_ms"] = step.DurationMs
	}
	r.lastEventID = evt.ID
	return evt
}

func knownStepKind(kind string) bool {
	for _, k := range StepKinds() {
		if k == kind {
			return true
		}
	}
	return false
}

// Plan publishes a plan step: the agent decided what to do.
func (r *Run) Plan(ctx context.Context, t Telemetry) (*Answer, error) {
	return r.Event(ctx, Step{EventType: eventPlan, StepKind: StepPlan, Telemetry: t})
}

// Retry publishes a retry step. attempt is the number of this attempt.
func (r *Run) Retry(ctx context.Context, attempt int, t Telemetry) (*Answer, error) {
	t.Attempt = attempt
	return r.Event(ctx, Step{EventType: eventRetry, StepKind: StepRetry, Telemetry: t})
}

// Reflect publishes a reflect step: the agent reconsidered.
func (r *Run) Reflect(ctx context.Context, t Telemetry) (*Answer, error) {
	return r.Event(ctx, Step{EventType: eventReflect, StepKind: StepReflect, Telemetry: t})
}

// NeedsApproval publishes a step that waits for a person. what goes in payload.request.
// The Traces screen shows the run as waiting.
func (r *Run) NeedsApproval(ctx context.Context, what string, t Telemetry) (*Answer, error) {
	return r.Event(ctx, Step{
		EventType: eventApproval, StepKind: StepHumanApproval,
		Payload: map[string]any{"request": what}, Telemetry: t,
	})
}

// Complete publishes the final step. A second call, or a call after Fail, sends nothing
// and returns nil, nil.
func (r *Run) Complete(ctx context.Context, t Telemetry) (*Answer, error) {
	if !r.finish() {
		return nil, nil
	}
	return r.Event(ctx, Step{EventType: eventComplete, StepKind: StepComplete, Telemetry: t})
}

// Fail publishes agent.failed with the cause's text, and ends the run: a later Complete
// sends nothing. A second call sends nothing and returns nil, nil.
func (r *Run) Fail(ctx context.Context, cause error) (*Answer, error) {
	if !r.finish() {
		return nil, nil
	}
	text := ""
	if cause != nil {
		text = cause.Error()
	}
	return r.Event(ctx, Step{EventType: eventFailed, StepKind: StepToolCall, Telemetry: Telemetry{Error: text}})
}

// finish marks the run finished and reports whether it was open.
func (r *Run) finish() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.finished {
		return false
	}
	r.finished = true
	return true
}

// Tool runs fn as a timed tool call, then publishes tool.call, or tool.call.failed with
// fn's error. It returns fn's error unchanged; a failed publish never hides it. Use
// TimeTool to also get the service's answer.
func (r *Run) Tool(ctx context.Context, toolName string, attempt int, fn func(context.Context) error) error {
	_, err := r.TimeTool(ctx, Telemetry{ToolName: toolName, Attempt: attempt}, fn)
	return err
}

// Published is the outcome of publishing a timed tool call: the service's answer, or the
// error of the publish.
type Published struct {
	Answer *Answer
	Err    error
}

// TimeTool runs fn as a timed tool call with the given telemetry, then publishes it.
// t.ToolName names the tool; t.Attempt is 1 when zero; t.DurationMs is set to the measured
// time. It returns the outcome of the publish, and fn's error unchanged.
func (r *Run) TimeTool(ctx context.Context, t Telemetry, fn func(context.Context) error) (Published, error) {
	if t.Attempt == 0 {
		t.Attempt = defaultAttempt
	}
	started := r.client.now()
	toolErr := fn(ctx)
	t.DurationMs = r.client.now().Sub(started).Milliseconds()
	step := Step{EventType: eventTool, StepKind: StepToolCall, Telemetry: t, timed: true}
	if toolErr != nil {
		step.EventType = eventToolFail
		step.Error = toolErr.Error()
		if step.Error == "" {
			step.Error = toolFailedText
		}
	}
	answer, err := r.Event(ctx, step)
	return Published{Answer: answer, Err: err}, toolErr
}
