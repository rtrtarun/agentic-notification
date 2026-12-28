package agentpulse

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The fixed error texts. They are pinned by the SDK contract (sdk/contract/README.md), so
// every SDK uses the same words. The texts for 401 and 5xx are fixed so that nothing the
// server says (which could echo a header) reaches a log.
const (
	keyRejectedText  = "the API key was rejected"
	serverFaultText  = "AgentPulse had a problem"
	unreachableText  = "AgentPulse could not be reached"
	timeoutText      = "AgentPulse did not answer in time"
	cancelledText    = "the call to AgentPulse was cancelled"
	notJSONText      = "AgentPulse answered with something that is not JSON"
	refusedText      = "request refused"
	maxErrorTextRune = 300
)

// ErrUnknownStepKind is returned, before anything is sent, for a step kind that is not one
// of StepKinds. It is an argument error, not an *Error.
var ErrUnknownStepKind = errors.New("agentpulse: unknown step kind")

// Error is the error of a call that the service refused, or that got no usable answer.
//
// Status is the HTTP status, or 0 when no HTTP answer came (the service could not be
// reached or did not answer in time). RetryAfter is the wait from the answer's Retry-After
// header (sent with 429 and 503), or 0 when there is none. The SDK never retries by itself:
// the caller decides.
//
// Message never contains the API key.
type Error struct {
	// Status is the HTTP status, or 0 when no HTTP answer came.
	Status int
	// RetryAfter is the whole seconds of Retry-After, or 0 when absent or not a whole number.
	RetryAfter time.Duration
	// Message is a safe text: a fixed text, or the service's own text for a 4xx answer.
	Message string

	cause error
}

// Error returns the safe message.
func (e *Error) Error() string { return e.Message }

// Unwrap returns the transport error behind an error without a status, such as
// context.DeadlineExceeded or context.Canceled, so errors.Is works on it.
func (e *Error) Unwrap() error { return e.cause }

// refusal builds the error for a non-2xx answer.
func refusal(status int, header http.Header, body []byte) *Error {
	return &Error{Status: status, RetryAfter: retryAfter(header), Message: describe(status, body)}
}

// describe gives the service's own message for a refusal, and a fixed text for 401 and 5xx.
func describe(status int, body []byte) string {
	if status == http.StatusUnauthorized {
		return keyRejectedText
	}
	if status >= http.StatusInternalServerError {
		return fmt.Sprintf("%s (status %d)", serverFaultText, status)
	}
	var answer struct {
		Error any `json:"error"`
	}
	text := ""
	if json.Unmarshal(body, &answer) == nil {
		if s, ok := answer.Error.(string); ok {
			text = s
		}
	}
	if text == "" {
		text = refusedText
	}
	return fmt.Sprintf("%s (status %d)", cut(text), status)
}

// retryAfter reads Retry-After as whole seconds. An HTTP date or any other form gives 0.
func retryAfter(header http.Header) time.Duration {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return 0
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return 0
		}
	}
	seconds, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

// cut shortens a text to at most maxErrorTextRune characters.
func cut(text string) string {
	runes := []rune(text)
	if len(runes) <= maxErrorTextRune {
		return text
	}
	return string(runes[:maxErrorTextRune])
}
