package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"time"

	"github.com/agentpulse/notification-service/pkg/notification"
)

// WebhookTimeout bounds one webhook POST.
const WebhookTimeout = 10 * time.Second

// ErrBlockedAddress is returned when a webhook resolves to a private or loopback address.
var ErrBlockedAddress = errors.New("webhook target resolves to a blocked address")

// WebhookProvider POSTs a JSON {"text": ...} body to every Slack and Teams webhook
// URL on the request. A failing URL does not stop the others.
type WebhookProvider struct {
	client *http.Client
}

// NewWebhookProvider returns a provider using the default client.
// With blockPrivate set, connections to loopback, private, link-local and
// unspecified addresses are refused at dial time, which also defeats DNS
// rebinding because the check sees the address actually being dialled.
func NewWebhookProvider(blockPrivate bool) *WebhookProvider {
	return &WebhookProvider{client: NewGuardedClient(blockPrivate, WebhookTimeout)}
}

// NewGuardedClient returns an HTTP client for calls to a URL a person configured. It never
// follows redirects (a redirect could point at an internal host the allow-list never saw), uses
// no proxy, and bounds a whole call by timeout. With blockPrivate set it refuses loopback,
// private, link-local, unspecified and multicast addresses when connecting, after DNS
// resolution, which also defeats DNS rebinding.
func NewGuardedClient(blockPrivate bool, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout}
	if blockPrivate {
		dialer.Control = refusePrivateAddresses
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     &http.Transport{DialContext: dialer.DialContext, Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Name identifies the provider.
func (p *WebhookProvider) Name() string { return "webhook" }

// Send delivers to every webhook URL and returns all failures joined.
func (p *WebhookProvider) Send(ctx context.Context, req notification.NotificationRequest) error {
	urls := append(append([]string{}, req.SlackWebhookURLs...), req.TeamsWebhookURLs...)
	if len(urls) == 0 {
		return nil
	}
	payload, err := json.Marshal(map[string]string{
		"text": fmt.Sprintf("%s\n\nAgent: %s\nGroup: %s", req.Message, req.Agent.Name, req.Agent.Group),
	})
	if err != nil {
		return fmt.Errorf("marshal webhook payload: %w", err)
	}

	var errs []error
	for _, target := range urls {
		if err := p.post(ctx, target, payload); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (p *WebhookProvider) post(ctx context.Context, target string, payload []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		// The parse error quotes the URL, and the path of a webhook URL is its credential.
		return errors.New("build webhook request: invalid URL")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		// url.Error repeats the URL. Send errors are logged, so keep only the cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("post webhook: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}
	return nil
}

// refusePrivateAddresses is a net.Dialer Control hook run after DNS resolution.
func refusePrivateAddresses(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); ip == nil || isBlockedIP(ip) {
		return ErrBlockedAddress
	}
	return nil
}

func isBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}
