// Package actions turns a person's click on an action link into one signed callback to the app
// and one feedback signal (milestone 40b-3).
//
// A link carries a signed token. A GET shows a confirmation page and changes nothing, so link
// scanners and previews cannot act; the page's form (a POST with a CSRF value bound to the
// token) acts once. The token is a secret that lives in a URL path: nothing here logs it, puts
// it in an error, or stores it (only its SHA-256 is stored, to mark it used).
//
// A click is a layer 4 signal and an outbound callback. It never calls the pipeline, never
// changes an event's class or decision, and works the same on a critical notification. No AI.
package actions

import (
	"context"
	"errors"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

const (
	// TokenTTL is how long a link works, counted from the notification's stored time.
	TokenTTL = 7 * 24 * time.Hour
	// MaxTokenLen is the longest token read or minted, in characters.
	MaxTokenLen = 1024
	// MinSecretLen is the shortest signing secret accepted, in bytes.
	MinSecretLen = 32
	// FormField is the name of the form's hidden CSRF input.
	FormField = "csrf"
	// MaxFormBytes bounds the body of a POST.
	MaxFormBytes = 4 << 10
	// MaxIDLen bounds the app's task or job id, in characters.
	MaxIDLen = 128
	// MaxViewURLLen bounds the view link shown after an action.
	MaxViewURLLen = 2048
)

// Errors the HTTP layer maps to a page and a status. None carries the token or a claim.
var (
	// ErrInvalid means the token is malformed, forged, names an unknown action, or its
	// notification is gone or not that person's.
	ErrInvalid = errors.New("this link isn't valid")
	// ErrExpired means the token's time has passed.
	ErrExpired = errors.New("this link has expired")
	// ErrForbidden means the CSRF value is missing or wrong.
	ErrForbidden = errors.New("the form is not valid")
	// ErrNotReady means callbacks are not configured, or the tenant has no callback URL.
	ErrNotReady = errors.New("callbacks are not ready")
)

// Action is one entry of the fixed action table.
type Action struct {
	// Key is the actionUrls key and the token's action.
	Key string
	// Callback is the callback body's action; empty for a plain link (view).
	Callback string
	// Duration is set for snooze only.
	Duration string
	// IDField is the payload key (and callback key) of the id the app needs: taskId or jobId.
	IDField string
	// Label is the default button text.
	Label string
	// Signal is the feedback signal a click records.
	Signal string
}

// Tokenized reports whether a link of this action carries a token.
func (a Action) Tokenized() bool { return a.Callback != "" }

// Table returns the fixed actions, in the order links are shown.
func Table() []Action {
	return []Action{
		{Key: "complete", Callback: "complete", IDField: "taskId", Label: "Mark done", Signal: feedback.SignalActed},
		{Key: "snooze_2h", Callback: "snooze", Duration: "2h", IDField: "taskId", Label: "Snooze 2h", Signal: feedback.SignalSnoozed},
		{Key: "approve", Callback: "approve", IDField: "jobId", Label: "Approve", Signal: feedback.SignalActed},
		{Key: "reject", Callback: "reject", IDField: "jobId", Label: "Reject", Signal: feedback.SignalActed},
		{Key: "unblock", Callback: "unblock", IDField: "taskId", Label: "Unblock and set In Progress", Signal: feedback.SignalActed},
		{Key: "view", Label: "View"},
	}
}

// Lookup returns the action with this key.
func Lookup(key string) (Action, bool) {
	for _, a := range Table() {
		if a.Key == key {
			return a, true
		}
	}
	return Action{}, false
}

// Use identifies a token that is being marked used. The hash is SHA-256 of the token in hex.
type Use struct {
	TokenHash string
	TenantID  string
}

// Store marks tokens used, once, together with what the click causes.
type Store interface {
	// Redeem marks the token used and, in the same transaction, queues job and records fb. It
	// reports false, and changes nothing, when the token was already used. When the job or the
	// signal cannot be written the mark is rolled back too, so the link still works.
	Redeem(ctx context.Context, use Use, job delivery.Job, fb feedback.EventFeedback) (bool, error)
	// Used reports whether the token (by hash) has been used.
	Used(ctx context.Context, tenantID, tokenHash string) (bool, error)
}
