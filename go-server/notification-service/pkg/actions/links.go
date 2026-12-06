package actions

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
)

const (
	// linkPath is the route a link points at, before the token.
	linkPath = "/v1/actions/"
	// maxLineChars is the longest line a plain-text email may carry (RFC 5322 allows 998). A link
	// that would make a longer line is left out of the email.
	maxLineChars = 998
	actionsHead  = "Actions"
)

// Link is one action link of a message.
type Link struct {
	// Key is the action key.
	Key string
	// Label is the text shown: the app's override or the action's default.
	Label string
	// URL is the platform's action URL with the token (a secret), or the app's own view URL.
	URL string
}

// Linker makes the action links of a notification. It does no I/O: a link is the public base URL
// and a token computed from the notification's own fields, so building links can never block or
// fail a send. A token is a secret: nothing here logs one.
type Linker struct {
	codec   *Codec
	baseURL string
}

// NewLinker returns a Linker that points links at baseURL (no trailing slash) and signs them
// with codec. It refuses a missing codec or base URL: callers then simply have no Linker and
// messages carry no links.
func NewLinker(codec *Codec, baseURL string) (*Linker, error) {
	if codec == nil || baseURL == "" {
		return nil, errors.New("action links need a signing codec and a public base URL")
	}
	return &Linker{codec: codec, baseURL: strings.TrimRight(baseURL, "/")}, nil
}

// Links returns the links of evt in the fixed order of the action table: one per key of
// payload.actionUrls whose action can be made. It returns nothing for an event without
// actionUrls or without a stored time. An action that cannot be made (no id in the payload, a
// token that does not mint, a view URL that is not https) is left out, never an error.
// evt.CreatedAt must be the time the event is stored with, so every message of one notification
// carries the same token.
func (l *Linker) Links(evt event.Event) []Link {
	if l == nil || evt.CreatedAt.IsZero() {
		return nil
	}
	urls, ok := evt.Payload[PayloadActionURLs].(map[string]any)
	if !ok || len(urls) == 0 {
		return nil
	}
	labels, _ := evt.Payload[PayloadActionLabels].(map[string]any)
	var out []Link
	for _, act := range Table() {
		raw, present := urls[act.Key]
		if !present {
			continue
		}
		var target string
		if act.Tokenized() {
			if !hasID(evt.Payload, act) {
				continue
			}
			token, err := l.codec.Mint(evt.TenantID, evt.RecipientID, evt.ID, act.Key, evt.CreatedAt)
			if err != nil {
				continue
			}
			target = l.baseURL + linkPath + token
		} else if s, isString := raw.(string); isString && validViewURL(s) {
			target = s
		} else {
			continue
		}
		out = append(out, Link{Key: act.Key, Label: labelFor(act, labels), URL: target})
	}
	return out
}

// Decorate returns body with an "Actions" block appended: one "Label: URL" line per link. Links
// whose line would pass 998 characters are left out. With no links it returns body unchanged.
func (l *Linker) Decorate(evt event.Event, body string) string {
	var lines []string
	for _, link := range l.Links(evt) {
		line := link.Label + ": " + link.URL
		if utf8.RuneCountInString(line) <= maxLineChars {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return body
	}
	return strings.TrimRight(body, "\r\n") + "\n\n" + actionsHead + "\n" + strings.Join(lines, "\n")
}

// ActionLinks returns the links of evt as message buttons, in the same order and with the same
// tokens as Links. Like Links it never fails and does no I/O.
func (l *Linker) ActionLinks(evt event.Event) []notification.ActionLink {
	var out []notification.ActionLink
	for _, link := range l.Links(evt) {
		out = append(out, notification.ActionLink{Key: link.Key, Label: link.Label, URL: link.URL})
	}
	return out
}

// hasID reports whether the payload holds the id the action's callback needs.
func hasID(payload map[string]any, act Action) bool {
	id, ok := payload[act.IDField].(string)
	return ok && id != "" && utf8.RuneCountInString(id) <= MaxIDLen
}

// labelFor returns the app's label for the action when it is a valid one, else the default.
func labelFor(act Action, labels map[string]any) string {
	if text, ok := labels[act.Key].(string); ok && validLabel(text) {
		return text
	}
	return act.Label
}

// Decorator adds action links to the text of a queued tenant email when it is sent. It reads the
// stored notification, so the job itself never holds a link or a token.
type Decorator struct {
	linker *Linker
	events Events
}

// NewDecorator returns a Decorator that builds links with linker for notifications read from events.
func NewDecorator(linker *Linker, events Events) *Decorator {
	return &Decorator{linker: linker, events: events}
}

// Decorate returns body with the links of the notification that job j is about. A notification
// that cannot be found gets the plain body; a failed read is an error (the job is retried).
// The error never carries a link or a token.
func (d *Decorator) Decorate(ctx context.Context, j delivery.Job, body string) (string, error) {
	evt, ok, err := d.events.GetForRecipient(ctx, j.TenantID, j.RecipientID, j.EventID)
	if err != nil {
		return "", fmt.Errorf("look up notification for its links: %w", err)
	}
	if !ok {
		return body, nil
	}
	return d.linker.Decorate(evt, body), nil
}

// ActionLinks returns the buttons of the notification that job j is about, for a Slack message.
// A notification that cannot be found has none; a failed read is an error (the job is retried).
// The error never carries a link or a token.
func (d *Decorator) ActionLinks(ctx context.Context, j delivery.Job) ([]notification.ActionLink, error) {
	evt, ok, err := d.events.GetForRecipient(ctx, j.TenantID, j.RecipientID, j.EventID)
	if err != nil {
		return nil, fmt.Errorf("look up notification for its links: %w", err)
	}
	if !ok {
		return nil, nil
	}
	return d.linker.ActionLinks(evt), nil
}
