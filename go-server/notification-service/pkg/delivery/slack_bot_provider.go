package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/notification"
)

const (
	// SlackBotTimeout bounds one chat.postMessage call.
	SlackBotTimeout = 10 * time.Second
	// slackActionIDPrefix starts the action_id of every button. Slack rejects a button without
	// one with invalid_blocks, even when it has a url.
	slackActionIDPrefix = "ap_action_"
	// maxSlackTextChars keeps a section under Slack's 3000 character limit.
	maxSlackTextChars = 2900
	// maxSlackButtons is Slack's limit of elements in one actions block.
	maxSlackButtons = 25
	// maxSlackButtonURLChars is Slack's limit for a button's url.
	maxSlackButtonURLChars = 3000
	// maxSlackResponseBytes bounds what is read of a Slack answer.
	maxSlackResponseBytes = 64 << 10
	maxSlackErrorCodeLen  = 40
)

// slackUserPattern is the shape of a Slack user id. A value of any other shape (a channel id
// for one) is refused, so the bot only ever opens direct messages.
var slackUserPattern = regexp.MustCompile(`^[UW][A-Z0-9]+$`)

// slackCodePattern is the shape of an error code worth keeping in a job's last error.
var slackCodePattern = regexp.MustCompile(`^[a-z0-9_]+$`)

// slackRetryable are Slack's error codes that mean "try again later"; every other code is permanent.
var slackRetryable = map[string]bool{
	"ratelimited": true, "rate_limited": true, "internal_error": true, "fatal_error": true,
	"service_unavailable": true, "request_timeout": true,
}

// RetryAfterError is a retryable failure after which the sender asks to wait at least After
// (Slack's Retry-After). The dispatcher waits the longer of After and its own backoff.
type RetryAfterError struct {
	After time.Duration
	Err   error
}

// Error implements error.
func (e *RetryAfterError) Error() string { return e.Err.Error() }

// Unwrap returns the cause.
func (e *RetryAfterError) Unwrap() error { return e.Err }

// SlackBotProvider sends a direct message to each Slack user id on the request, as one bot
// (chat.postMessage to a user id opens the DM). It is a provider like any other: nothing in the
// domain or the pipeline imports it. The token is never logged and never appears in an error.
type SlackBotProvider struct {
	client  *http.Client
	token   string
	baseURL string
}

// NewSlackBotProvider returns a provider that calls baseURL (Slack's API; only tests change it)
// with the bot token. The client has a 10-second timeout, follows no redirect and uses no proxy.
func NewSlackBotProvider(token, baseURL string) (*SlackBotProvider, error) {
	if token == "" {
		return nil, errors.New("slack bot token is empty")
	}
	// The same rule as the configuration: the token only ever goes to slack.com (or a local fake).
	if err := config.ValidateSlackAPIURL(baseURL); err != nil {
		return nil, fmt.Errorf("slack api url refused: %w", err)
	}
	return &SlackBotProvider{
		client: NewGuardedClient(false, SlackBotTimeout), token: token, baseURL: strings.TrimRight(baseURL, "/"),
	}, nil
}

// Name identifies the provider.
func (p *SlackBotProvider) Name() string { return "slack-bot" }

// Send direct-messages every Slack user id on the request and returns all failures joined. It
// does nothing without user ids.
func (p *SlackBotProvider) Send(ctx context.Context, req notification.NotificationRequest) error {
	var errs []error
	for _, id := range req.SlackUserIDs {
		if err := p.post(ctx, id, req); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type slackReply struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

func (p *SlackBotProvider) post(ctx context.Context, userID string, req notification.NotificationRequest) error {
	if !slackUserPattern.MatchString(userID) {
		return fmt.Errorf("%w: not a slack user id", ErrPermanent)
	}
	body, err := json.Marshal(slackBody(userID, req))
	if err != nil {
		return fmt.Errorf("marshal slack message: %w", err)
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat.postMessage", bytes.NewReader(body))
	if err != nil {
		return errors.New("build slack request")
	}
	hreq.Header.Set("Content-Type", "application/json; charset=utf-8")
	hreq.Header.Set("Authorization", "Bearer "+p.token)
	resp, err := p.client.Do(hreq)
	if err != nil {
		return p.transportError(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxSlackResponseBytes))
	return p.outcome(resp, data)
}

// transportError drops the request URL and the token from a network error.
func (p *SlackBotProvider) transportError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("slack request failed: %s", strings.ReplaceAll(err.Error(), p.token, "<token>"))
}

// outcome maps Slack's answer to nil, a retryable error or a permanent one.
func (p *SlackBotProvider) outcome(resp *http.Response, data []byte) error {
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return &RetryAfterError{After: retryAfter(resp), Err: errors.New("slack rate limited the request")}
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout:
		return fmt.Errorf("slack returned status %d", resp.StatusCode)
	}
	var reply slackReply
	if err := json.Unmarshal(data, &reply); err != nil {
		if resp.StatusCode >= 400 {
			return fmt.Errorf("%w: slack returned status %d", ErrPermanent, resp.StatusCode)
		}
		return errors.New("slack returned an unreadable answer")
	}
	if reply.OK {
		return nil
	}
	code := reply.Error
	if len(code) > maxSlackErrorCodeLen || !slackCodePattern.MatchString(code) {
		code = "unknown_error"
	}
	if slackRetryable[code] {
		return &RetryAfterError{After: retryAfter(resp), Err: fmt.Errorf("slack error: %s", code)}
	}
	return fmt.Errorf("%w: slack error: %s", ErrPermanent, code)
}

// retryAfter reads the Retry-After header in seconds; 0 when absent or not a positive number.
func retryAfter(resp *http.Response) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After")))
	if err != nil || secs <= 0 {
		return 0
	}
	if d := time.Duration(secs) * time.Second; d < maxBackoff {
		return d
	}
	return maxBackoff
}

// slackBody is the chat.postMessage body: the text as one section and the links as one block of
// url buttons. Previews are off, and every button has the action_id Slack requires.
func slackBody(userID string, req notification.NotificationRequest) map[string]any {
	title := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(req.Title))
	text := slackEscape(title)
	if title != "" {
		text = "*" + text + "*"
	}
	if msg := slackEscape(strings.TrimSpace(req.Message)); msg != "" {
		text += "\n" + msg
	}
	text = truncateRunes(text, maxSlackTextChars)
	blocks := []any{map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": text}}}
	var buttons []any
	for _, a := range req.Actions {
		if len(buttons) == maxSlackButtons || a.URL == "" || a.Label == "" || utf8.RuneCountInString(a.URL) > maxSlackButtonURLChars {
			continue
		}
		buttons = append(buttons, map[string]any{
			"type": "button", "action_id": slackActionIDPrefix + a.Key, "url": a.URL,
			"text": map[string]any{"type": "plain_text", "text": a.Label},
		})
	}
	if len(buttons) > 0 {
		blocks = append(blocks, map[string]any{"type": "actions", "elements": buttons})
	}
	return map[string]any{
		"channel": userID, "text": text, "blocks": blocks, "unfurl_links": false, "unfurl_media": false,
	}
}

// slackEscape escapes the three characters Slack treats as markup.
func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func truncateRunes(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}
