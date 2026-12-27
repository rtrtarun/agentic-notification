package appnotify

import (
	"errors"
	"fmt"
	"regexp"
	"unicode"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/actions"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

const (
	// DefaultSource is the source of a request that names none.
	DefaultSource = "taskify"

	maxTitleChars = 500
	maxBodyChars  = 20000

	payloadPriorityHint  = "priorityHint"
	payloadBypassDigest  = "bypassDigest"
	maxRequestedChannels = 5
)

var (
	sourcePattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,49}$`)
	eventTypePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

	knownChannels = map[string]bool{"slack": true, "email": true, "in_app": true, "webhook": true, "digest": true}
	knownHints    = map[string]bool{"critical": true, "high": true, "medium": true, "low": true}
)

// ValidationError names the request field that was refused. It never repeats the value: a
// title, body or id may be personal.
type ValidationError struct {
	Field   string
	Message string
}

// Error implements error.
func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

func invalid(field, format string, args ...any) error {
	return &ValidationError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// IsInvalid reports whether err is a request validation problem (a 400), as opposed to a
// failure the caller should retry.
func IsInvalid(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve) || errors.Is(err, tenant.ErrInvalid)
}

// normalise checks every field and returns the request with the source defaulted. Nothing is
// trimmed or rewritten, except that U+0000 is removed from the text and payload (not from the
// identifiers) before the checks, because it cannot be stored: any other value is accepted as
// sent or refused. The first bad field is named.
func normalise(r Request) (Request, error) {
	r.Source = event.StripNULString(r.Source)
	r.EventType = event.StripNULString(r.EventType)
	r.Title = event.StripNULString(r.Title)
	r.Body = event.StripNULString(r.Body)
	r.Payload = event.StripNULMap(r.Payload)
	if err := tenant.ValidateExternal(r.TenantID); err != nil {
		return r, err
	}
	if err := tenant.ValidateUserID(r.UserID); err != nil {
		return r, err
	}
	if err := tenant.ValidateIdempotencyKey(r.IdempotencyKey); err != nil {
		return r, err
	}
	if r.Source == "" {
		r.Source = DefaultSource
	}
	if !sourcePattern.MatchString(r.Source) {
		return r, invalid("source", "must be 1 to 50 characters of lowercase letters, digits, '.', '_' or '-', starting with a letter or digit")
	}
	if !eventTypePattern.MatchString(r.EventType) {
		return r, invalid("eventType", "is required: 1 to 100 characters of letters, digits, '.', '_' or '-', starting with a letter or digit")
	}
	if err := checkTitle(r.Title); err != nil {
		return r, err
	}
	if r.Body == "" || utf8.RuneCountInString(r.Body) > maxBodyChars {
		return r, invalid("body", "is required and must be at most %d characters", maxBodyChars)
	}
	if err := checkChannels(r.Channels); err != nil {
		return r, err
	}
	if r.PriorityHint != "" && !knownHints[r.PriorityHint] {
		return r, invalid(payloadPriorityHint, "must be critical, high, medium or low")
	}
	if v, present := r.Payload[payloadBypassDigest]; present {
		if _, ok := v.(bool); !ok {
			return r, invalid("payload.bypassDigest", "must be true or false")
		}
	}
	if err := actions.ValidatePayload(r.Payload); err != nil {
		return r, invalid(err.Field, "%s", err.Message)
	}
	return r, nil
}

// checkTitle requires one line: any control character or line separator, a line break
// included, is refused rather than rewritten.
func checkTitle(title string) error {
	if title == "" || utf8.RuneCountInString(title) > maxTitleChars {
		return invalid("title", "is required and must be at most %d characters", maxTitleChars)
	}
	for _, c := range title {
		if unicode.IsControl(c) || c == ' ' || c == ' ' {
			return invalid("title", "must be one line without control characters or line breaks")
		}
	}
	return nil
}

func checkChannels(channels []string) error {
	if channels == nil {
		return nil
	}
	if len(channels) == 0 {
		return invalid("channels", "must name at least one channel, or be left out")
	}
	seen := make(map[string]bool, maxRequestedChannels)
	for _, c := range channels {
		if !knownChannels[c] {
			return invalid("channels", "may only contain slack, email, in_app, webhook and digest")
		}
		if seen[c] {
			return invalid("channels", "lists a channel twice")
		}
		seen[c] = true
	}
	return nil
}
