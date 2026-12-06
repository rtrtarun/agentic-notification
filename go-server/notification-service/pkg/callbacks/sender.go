package callbacks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
)

const (
	// MaxAttempts is the attempt limit of a callback job: with the delivery backoff (30 seconds,
	// doubling, capped at one hour) twelve attempts span about five hours.
	MaxAttempts = 12
	// Timeout bounds one callback POST.
	Timeout = 10 * time.Second
	// maxDrain bounds how much of an answer is read so the connection can be reused.
	maxDrain = 4 << 10
)

// Sender sends callback jobs. It implements delivery.JobSender.
//
// The URL is read when the job is sent, so a changed or removed URL is honoured; the stored job
// body is posted byte for byte on every attempt, and only the timestamp and signature change.
type Sender struct {
	urls   Store
	policy Policy
	signer *Signer
	client *http.Client
	now    func() time.Time
}

// NewSender returns a Sender. client should come from delivery.NewGuardedClient, which refuses
// private addresses and redirects.
func NewSender(urls Store, policy Policy, signer *Signer, client *http.Client) *Sender {
	return &Sender{urls: urls, policy: policy, signer: signer, client: client, now: time.Now}
}

// WithClock replaces the clock the timestamp is read from; for tests.
func (s *Sender) WithClock(now func() time.Time) *Sender {
	s.now = now
	return s
}

// Send posts the job's message (the JSON body) to the tenant's callback URL. 2xx is success;
// 408, 429, 5xx, network errors and "no callback URL set" are retried; any other answer, a
// URL the policy no longer allows and a private address are permanent. Errors never carry the URL, body or signature.
func (s *Sender) Send(ctx context.Context, j delivery.Job) error {
	if j.IsDefaultTenant() {
		return fmt.Errorf("%w: a callback needs a tenant", delivery.ErrPermanent)
	}
	cb, err := s.urls.Get(ctx, j.TenantID)
	if errors.Is(err, ErrNotFound) {
		return errors.New("no callback url is set for the tenant")
	}
	if err != nil {
		return fmt.Errorf("read callback url: %w", err)
	}
	if err := s.policy.Validate(cb.URL); err != nil {
		return fmt.Errorf("%w: the callback url is no longer allowed", delivery.ErrPermanent)
	}
	body := []byte(j.Message)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cb.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: build callback request", delivery.ErrPermanent)
	}
	ts := s.now().Unix()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(TimestampHeader, strconv.FormatInt(ts, 10))
	req.Header.Set(SignatureHeader, s.signer.Sign(ts, body))

	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, delivery.ErrBlockedAddress) {
			// The URL resolves to a private address; retrying for hours cannot change that.
			return fmt.Errorf("%w: the callback url resolves to a blocked address", delivery.ErrPermanent)
		}
		return fmt.Errorf("post callback: %w", withoutURL(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrain))
	return statusError(resp.StatusCode)
}

// withoutURL drops the *url.Error wrapper, whose text holds the whole URL.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func statusError(code int) error {
	switch {
	case code >= 200 && code < 300:
		return nil
	case code == http.StatusRequestTimeout, code == http.StatusTooManyRequests, code >= 500:
		return fmt.Errorf("callback answered status %d", code)
	}
	return fmt.Errorf("%w: callback answered status %d", delivery.ErrPermanent, code)
}
