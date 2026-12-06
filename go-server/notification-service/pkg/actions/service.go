package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/agentpulse/notification-service/pkg/callbacks"
	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

const (
	feedbackIDPrefix = "fa-"
	feedbackIDHexLen = 32
	payloadActionURL = "actionUrls"
	viewKey          = "view"
)

// Events finds the notification a token is about, scoped to the tenant and the recipient; ok is
// false when there is no such event (unknown, another tenant's or another person's).
type Events interface {
	GetForRecipient(ctx context.Context, tenantID, userID, eventID string) (evt event.Event, ok bool, err error)
}

// CallbackURLs says whether a tenant has registered a callback URL.
type CallbackURLs interface {
	Get(ctx context.Context, tenantID string) (callbacks.Callback, error)
}

// Preview is what the confirmation page shows.
type Preview struct {
	Label string
	Title string
	// Done is true when the token was already used.
	Done bool
}

// Result is the outcome of acting.
type Result struct {
	Label string
	// AlreadyDone is true for a replay: nothing was queued or recorded.
	AlreadyDone bool
	// ViewURL is the notification's https view link, if it has one.
	ViewURL string
}

// Service checks tokens and acts on them. It never calls the pipeline and never changes an event.
type Service struct {
	codec  *Codec
	store  Store
	events Events
	urls   CallbackURLs
	// callbacksOn is true when ACTIONS_CALLBACK_SECRET is set, so the dispatcher can send.
	callbacksOn bool
	now         func() time.Time
}

// NewService returns a Service. callbacksOn says whether callbacks can be sent at all.
func NewService(codec *Codec, store Store, events Events, urls CallbackURLs, callbacksOn bool) *Service {
	return &Service{codec: codec, store: store, events: events, urls: urls, callbacksOn: callbacksOn, now: time.Now}
}

// WithClock replaces the clock (also the codec's); for tests.
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	s.codec.WithClock(now)
	return s
}

// Codec returns the codec tokens are made and checked with.
func (s *Service) Codec() *Codec { return s.codec }

// Validate checks the token's format, signature and expiry and nothing else, with no database access.
func (s *Service) Validate(token string) error {
	_, _, err := s.codec.Verify(token)
	return err
}

// CSRF returns the form value the confirmation page of token must carry.
func (s *Service) CSRF(token string) string { return s.codec.CSRF(token) }

// Inspect backs the confirmation page. It writes nothing. It returns ErrInvalid or ErrExpired for a
// bad token, and ErrInvalid when the notification is gone or is not this person's.
func (s *Service) Inspect(ctx context.Context, token string) (Preview, error) {
	claims, act, err := s.codec.Verify(token)
	if err != nil {
		return Preview{}, err
	}
	evt, _, err := s.lookup(ctx, claims, act)
	if err != nil {
		return Preview{}, err
	}
	used, err := s.store.Used(ctx, claims.TenantID, Hash(token))
	if err != nil {
		return Preview{}, fmt.Errorf("check action token: %w", err)
	}
	return Preview{Label: act.Label, Title: evt.Title, Done: used}, nil
}

// Act performs the action once. The checks run in this order: format and signature, expiry, csrf,
// notification, readiness, redeem. ErrNotReady leaves the token alone: it is not marked
// used, so the link works once callbacks are set up. A replay answers AlreadyDone.
func (s *Service) Act(ctx context.Context, token, csrf string) (Result, error) {
	claims, act, err := s.codec.Verify(token)
	if err != nil {
		return Result{}, err
	}
	if !s.codec.ValidCSRF(token, csrf) {
		return Result{}, ErrForbidden
	}
	evt, id, err := s.lookup(ctx, claims, act)
	if err != nil {
		return Result{}, err
	}
	if err := s.ready(ctx, claims.TenantID); err != nil {
		return Result{}, err
	}
	now := s.now().UTC()
	hash := Hash(token)
	job, err := callbackJob(token, claims, act, id, now)
	if err != nil {
		return Result{}, fmt.Errorf("build callback: %w", err)
	}
	fb := feedback.EventFeedback{
		ID: feedbackIDPrefix + hash[:feedbackIDHexLen], EventID: evt.ID, UserID: claims.UserID, Action: act.Signal,
		SnoozeDuration: act.Duration, Source: evt.Source, EventType: evt.EventType, Repository: evt.Repository, CreatedAt: now,
	}
	if act.IDField == "taskId" {
		fb.TaskID = id
	}
	redeemed, err := s.store.Redeem(ctx, Use{TokenHash: hash, TenantID: claims.TenantID}, job, fb)
	if err != nil {
		return Result{}, fmt.Errorf("redeem action token: %w", err)
	}
	return Result{Label: act.Label, AlreadyDone: !redeemed, ViewURL: viewURL(evt)}, nil
}

// lookup reads the notification and the id the callback needs. A missing notification or id is
// ErrInvalid: the link is not one the platform can act on.
func (s *Service) lookup(ctx context.Context, c Claims, act Action) (event.Event, string, error) {
	evt, ok, err := s.events.GetForRecipient(ctx, c.TenantID, c.UserID, c.NotificationID)
	if err != nil {
		return event.Event{}, "", fmt.Errorf("look up notification: %w", err)
	}
	if !ok {
		return event.Event{}, "", ErrInvalid
	}
	id, ok := evt.Payload[act.IDField].(string)
	if !ok || id == "" || len([]rune(id)) > MaxIDLen {
		return event.Event{}, "", ErrInvalid
	}
	return evt, id, nil
}

func (s *Service) ready(ctx context.Context, tenantID string) error {
	if !s.callbacksOn {
		return ErrNotReady
	}
	if _, err := s.urls.Get(ctx, tenantID); err != nil {
		if errors.Is(err, callbacks.ErrNotFound) {
			return ErrNotReady
		}
		return fmt.Errorf("read callback url: %w", err)
	}
	return nil
}

// callbackPayload is the callback body. The field order is the wire order, fixed so the body a
// receiver verifies is the body that was stored.
type callbackPayload struct {
	CallbackID     string `json:"callbackId"`
	TenantID       string `json:"tenantId"`
	UserID         string `json:"userId"`
	NotificationID string `json:"notificationId"`
	Action         string `json:"action"`
	Duration       string `json:"duration,omitempty"`
	TaskID         string `json:"taskId,omitempty"`
	JobID          string `json:"jobId,omitempty"`
	OccurredAt     string `json:"occurredAt"`
}

// CallbackBody builds the JSON body of the callback one click causes. It is stored in the job and
// sent byte for byte on every attempt.
func CallbackBody(callbackID string, c Claims, act Action, id string, at time.Time) ([]byte, error) {
	p := callbackPayload{
		CallbackID: callbackID, TenantID: c.TenantID, UserID: c.UserID, NotificationID: c.NotificationID,
		Action: act.Callback, Duration: act.Duration, OccurredAt: at.UTC().Format(time.RFC3339),
	}
	switch act.IDField {
	case "taskId":
		p.TaskID = id
	case "jobId":
		p.JobID = id
	}
	return json.Marshal(p)
}

func callbackJob(token string, c Claims, act Action, id string, now time.Time) (delivery.Job, error) {
	cbID := CallbackID(token)
	body, err := CallbackBody(cbID, c, act, id, now)
	if err != nil {
		return delivery.Job{}, err
	}
	return delivery.Job{
		ID: delivery.NewJobID(), EventID: cbID, Channel: delivery.ChannelCallback, Title: act.Callback,
		Message: string(body), Status: delivery.StatusPending, NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
		TenantID: c.TenantID, RecipientID: c.UserID,
	}, nil
}

// viewURL returns the https "view" link of the notification, or "" when it has none.
func viewURL(evt event.Event) string {
	urls, ok := evt.Payload[payloadActionURL].(map[string]any)
	if !ok {
		return ""
	}
	raw, ok := urls[viewKey].(string)
	if !ok || raw == "" || len(raw) > MaxViewURLLen {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return ""
	}
	return raw
}
