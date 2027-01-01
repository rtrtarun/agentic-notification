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
	"strings"
	"time"

	"github.com/agentpulse/notification-service/pkg/notification"
)

const (
	// DefaultNovuURL is Novu's hosted API.
	DefaultNovuURL = "https://api.novu.co"
	// DefaultNovuWorkflow is the workflow trigger identifier used when none is configured.
	DefaultNovuWorkflow = "attention-orchestration"
	novuTimeout         = 10 * time.Second
	novuTriggerPath     = "/v1/events/trigger"
	maxNovuReply        = 64 * 1024
)

// novuStatusWord is the shape of a Novu trigger status, for example "trigger_not_active". Only a
// reply value of this shape goes into an error, so a reply cannot put an address into a log.
var novuStatusWord = regexp.MustCompile(`^[a-z_]{1,64}$`)

// NovuProvider delivers email through Novu's trigger API. It sits behind the same
// Provider interface as every other channel, so nothing else in the service knows Novu
// exists, and replacing it with another vendor means writing another Provider.
//
// Each email recipient becomes a Novu subscriber and receives one workflow trigger.
// Slack, Teams and SMS are untouched: their own providers still send them.
type NovuProvider struct {
	baseURL  string
	apiKey   string
	workflow string
	client   *http.Client
}

// NewNovuProvider returns a provider for the Novu API at baseURL (empty means Novu's cloud).
// workflow is the trigger identifier of the Novu workflow that renders the message.
func NewNovuProvider(baseURL, apiKey, workflow string) (*NovuProvider, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("NOVU_API_KEY is required")
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultNovuURL
	}
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("NOVU_API_URL must be an http or https address")
	}
	if workflow == "" {
		workflow = DefaultNovuWorkflow
	}
	return &NovuProvider{
		baseURL: u.String(), apiKey: apiKey, workflow: workflow,
		// A redirect could carry the API key to another host.
		client: &http.Client{Timeout: novuTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

// Name identifies the provider.
func (p *NovuProvider) Name() string { return "novu" }

// Send triggers the workflow once per email recipient and returns every failure joined.
// The result is permanent only when every failure is. A request with no email recipients is a no-op.
func (p *NovuProvider) Send(ctx context.Context, req notification.NotificationRequest) error {
	var errs []error
	for _, to := range req.EmailRecipients {
		if err := p.trigger(ctx, to, req); err != nil {
			errs = append(errs, err)
			if ctx.Err() != nil {
				break // the time is over: the other recipients would fail at once
			}
		}
	}
	return joinFailures(errs...)
}

func (p *NovuProvider) trigger(ctx context.Context, recipient string, req notification.NotificationRequest) error {
	body, err := json.Marshal(map[string]any{
		"name": p.workflow,
		"to":   map[string]string{"subscriberId": recipient, "email": recipient},
		"payload": map[string]string{
			"title": req.Title, "message": req.Message, "agent": req.Agent.Name, "group": req.Agent.Group,
		},
	})
	if err != nil {
		return fmt.Errorf("encode novu trigger: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+novuTriggerPath, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build novu request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "ApiKey "+p.apiKey)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		// The error text of a failed request can include the URL, never the key, but keep it generic anyway.
		return errors.New("novu could not be reached")
	}
	defer resp.Body.Close()
	// A read error is not checked here: a reply that is not complete does not parse.
	reply, _ := io.ReadAll(io.LimitReader(resp.Body, maxNovuReply))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return checkNovuReply(reply)
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return fmt.Errorf("novu is not accepting triggers right now (status %d)", resp.StatusCode)
	default:
		// The request itself is wrong (bad key, unknown workflow, bad subscriber): retrying cannot help.
		return fmt.Errorf("%w: novu refused the trigger (status %d)", ErrPermanent, resp.StatusCode)
	}
}

// checkNovuReply reads the reply to an accepted request. Novu answers 2xx also when it does not run
// the workflow, so the trigger counts only when it is acknowledged and its status is "processed".
// The failure is not permanent: nothing was sent, and the operator can correct the workflow.
func checkNovuReply(reply []byte) error {
	var r struct {
		Data struct {
			Acknowledged bool   `json:"acknowledged"`
			Status       string `json:"status"`
		} `json:"data"`
	}
	status := "unknown"
	if err := json.Unmarshal(reply, &r); err == nil {
		if r.Data.Acknowledged && r.Data.Status == "processed" {
			return nil
		}
		if novuStatusWord.MatchString(r.Data.Status) {
			status = r.Data.Status
		}
	}
	return fmt.Errorf("novu did not process the trigger (status %s)", status)
}

// SMTPReserve is the time that FallbackProvider keeps for the fallback when the request has a
// deadline. The primary provider can use the rest, and all its recipients share that time.
const SMTPReserve = 15 * time.Second

// FallbackProvider tries a primary provider and, only if it fails, a fallback. It is how
// email goes through Novu with SMTP behind it.
//
// When the primary fails for some recipients only, the fallback still sends to all recipients.
// A recipient that the primary accepted can then get a second email. No alert is lost, and a
// duplicate is better than a missing critical email.
type FallbackProvider struct {
	primary, fallback Provider
	reserve           time.Duration
}

// NewFallbackProvider returns a provider that uses fallback when primary fails. It keeps
// SMTPReserve of the request deadline for the fallback.
func NewFallbackProvider(primary, fallback Provider) *FallbackProvider {
	return NewFallbackProviderWithReserve(primary, fallback, SMTPReserve)
}

// NewFallbackProviderWithReserve is NewFallbackProvider with a set reserve for the fallback.
func NewFallbackProviderWithReserve(primary, fallback Provider, reserve time.Duration) *FallbackProvider {
	return &FallbackProvider{primary: primary, fallback: fallback, reserve: reserve}
}

// Name lists both providers.
func (f *FallbackProvider) Name() string { return f.primary.Name() + ">" + f.fallback.Name() }

// Send uses the primary and, if it fails, the fallback. It returns an error only when both fail,
// and that error is permanent only when both failures are. The primary stops before the reserve
// starts, so a primary that hangs cannot use the time of the fallback.
func (f *FallbackProvider) Send(ctx context.Context, req notification.NotificationRequest) error {
	pctx, cancel := f.primaryContext(ctx)
	primaryErr := f.primary.Send(pctx, req)
	cancel()
	if primaryErr == nil {
		return nil
	}
	if ctx.Err() != nil {
		return primaryErr
	}
	if fallbackErr := f.fallback.Send(ctx, req); fallbackErr != nil {
		return joinFailures(primaryErr, fallbackErr)
	}
	return nil
}

// primaryContext limits the primary to the request deadline minus the reserve. The reserve is
// never more than half of the time that is left. A request with no deadline is not limited.
func (f *FallbackProvider) primaryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return ctx, func() {}
	}
	reserve := f.reserve
	if half := time.Until(deadline) / 2; reserve > half {
		reserve = half
	}
	reserve = max(reserve, 0)
	return context.WithDeadline(ctx, deadline.Add(-reserve))
}

// joinFailures joins delivery failures. One email job carries every recipient and both
// providers, so while any failure can still be fixed by a retry, the joined error must not
// match ErrPermanent; the permanent ones then keep their text only.
func joinFailures(errs ...error) error {
	retryable := false
	for _, err := range errs {
		retryable = retryable || (err != nil && !errors.Is(err, ErrPermanent))
	}
	if retryable {
		for i, err := range errs {
			if errors.Is(err, ErrPermanent) {
				errs[i] = errors.New(err.Error())
			}
		}
	}
	return errors.Join(errs...)
}
