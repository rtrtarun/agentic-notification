package actions

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"unicode"
	"unicode/utf8"
)

const (
	// PayloadActionURLs is the payload key that names the actions a notification offers.
	PayloadActionURLs = "actionUrls"
	// PayloadActionLabels is the payload key that overrides the text of an action's link.
	PayloadActionLabels = "actionLabels"
	// MaxLabelChars bounds a label override, in characters.
	MaxLabelChars = 40
)

// echoableKey is the shape of an action key worth repeating in an error. Anything else is named
// generically so a request cannot make the answer carry arbitrary text.
var echoableKey = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,40}$`)

// PayloadError names the request field that was refused. The message never repeats a value.
type PayloadError struct {
	Field   string
	Message string
}

// Error implements error.
func (e *PayloadError) Error() string { return e.Field + ": " + e.Message }

func bad(field, format string, args ...any) *PayloadError {
	return &PayloadError{Field: field, Message: fmt.Sprintf(format, args...)}
}

// ValidatePayload checks payload.actionUrls and payload.actionLabels of a /v1/notify request. It
// returns nil when neither is present. The first problem is returned, keys checked in sorted
// order so the answer for one payload is always the same:
//
//   - every key of actionUrls and actionLabels is in the action table, and every actionUrls
//     value is a string;
//   - complete, snooze_2h and unblock need payload.taskId, approve and reject need payload.jobId,
//     each a string of 1 to MaxIDLen characters;
//   - view is an https URL of at most MaxViewURLLen characters with no whitespace or control
//     characters (so it can neither split nor inject a line of a plain-text email);
//   - a label is a string of 1 to MaxLabelChars printable characters on one line.
func ValidatePayload(payload map[string]any) *PayloadError {
	if err := validateURLs(payload); err != nil {
		return err
	}
	return validateLabels(payload)
}

func validateURLs(payload map[string]any) *PayloadError {
	raw, present := payload[PayloadActionURLs]
	if !present || raw == nil {
		return nil
	}
	urls, ok := raw.(map[string]any)
	if !ok {
		return bad("payload."+PayloadActionURLs, "must be a JSON object")
	}
	for _, key := range sortedKeys(urls) {
		field := PayloadActionURLs + "." + keyName(key)
		act, known := Lookup(key)
		if !known {
			return bad(field, "is not a known action")
		}
		value, isString := urls[key].(string)
		if !isString {
			return bad(field, "must be a string")
		}
		if act.Tokenized() {
			if err := checkID(payload, act); err != nil {
				return err
			}
			continue
		}
		if !validViewURL(value) {
			return bad(field, "must be an https URL of at most %d characters without spaces or line breaks", MaxViewURLLen)
		}
	}
	return nil
}

func checkID(payload map[string]any, act Action) *PayloadError {
	field := "payload." + act.IDField
	raw, present := payload[act.IDField]
	if !present || raw == nil {
		return bad(field, "is required for %s.%s", PayloadActionURLs, act.Key)
	}
	id, ok := raw.(string)
	if !ok || id == "" || utf8.RuneCountInString(id) > MaxIDLen {
		return bad(field, "must be a string of 1 to %d characters (needed by %s.%s)", MaxIDLen, PayloadActionURLs, act.Key)
	}
	return nil
}

func validateLabels(payload map[string]any) *PayloadError {
	raw, present := payload[PayloadActionLabels]
	if !present || raw == nil {
		return nil
	}
	labels, ok := raw.(map[string]any)
	if !ok {
		return bad("payload."+PayloadActionLabels, "must be a JSON object")
	}
	for _, key := range sortedKeys(labels) {
		field := PayloadActionLabels + "." + keyName(key)
		if _, known := Lookup(key); !known {
			return bad(field, "is not a known action")
		}
		text, isString := labels[key].(string)
		if !isString || !validLabel(text) {
			return bad(field, "must be 1 to %d printable characters on one line", MaxLabelChars)
		}
	}
	return nil
}

// validLabel reports whether s is one line of 1 to MaxLabelChars printable characters.
func validLabel(s string) bool {
	n := utf8.RuneCountInString(s)
	if n == 0 || n > MaxLabelChars || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if !unicode.IsPrint(c) {
			return false
		}
	}
	return true
}

// validViewURL reports whether s is an https URL with a host, short enough, with no whitespace,
// control or line-separator character.
func validViewURL(s string) bool {
	if s == "" || len(s) > MaxViewURLLen || !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) || unicode.IsSpace(c) || c == ' ' || c == ' ' {
			return false
		}
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

func keyName(key string) string {
	if echoableKey.MatchString(key) {
		return key
	}
	return "(key)"
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
