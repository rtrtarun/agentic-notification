// Package appnotify is the application service behind POST /v1/notify: an app backend (such as
// Taskify) sends one notification for one person, and it goes through the attention pipeline.
//
// Submit validates the request, builds the event, serialises requests for the same
// idempotency key inside this process and calls the pipeline. Nothing here decides anything:
// rules, preferences, budgets and delivery are the pipeline's, and a critical event is
// delivered inline by it.
package appnotify

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/pipeline"
	"github.com/agentpulse/notification-service/pkg/tenant"
)

// ErrNotVisibleYet means a request repeats a key whose event exists but whose stored decision
// could not be read, which happens only while another replica is still finishing the first
// request. The caller should retry.
var ErrNotVisibleYet = errors.New("the first request for this key has not finished")

// Pipeline is the part of the attention pipeline Submit uses.
type Pipeline interface {
	Handle(ctx context.Context, evt event.Event) (event.Event, error)
}

// Request is one notification for one person. Field names are the wire names of POST /v1/notify.
type Request struct {
	TenantID       string         `json:"tenantId"`
	UserID         string         `json:"userId"`
	IdempotencyKey string         `json:"idempotencyKey"`
	Source         string         `json:"source"`
	EventType      string         `json:"eventType"`
	Title          string         `json:"title"`
	Body           string         `json:"body"`
	Channels       []string       `json:"channels"`
	PriorityHint   string         `json:"priorityHint"`
	Payload        map[string]any `json:"payload"`
}

// Result is the answer to a request. For a repeat of a key (Duplicate) the class and status are
// the stored values of the first request.
type Result struct {
	ID             string
	Duplicate      bool
	AttentionClass string
	DecisionStatus string
}

// Service accepts app notifications.
type Service struct {
	pipeline  Pipeline
	decisions event.TenantDecisionReader
	locks     *keyLock
}

// NewService returns a Service over the pipeline. decisions reads the stored outcome of an
// earlier request, to answer a repeated key.
func NewService(p Pipeline, decisions event.TenantDecisionReader) *Service {
	return &Service{pipeline: p, decisions: decisions, locks: newKeyLock()}
}

// Submit validates the request and runs it through the pipeline.
//
// The first request for a (tenant, idempotency key) pair wins: a repeat, even with a different
// body, is answered as a duplicate with the first request's stored class and status and
// delivers nothing. Concurrent requests for one key are serialised, the later one waiting only
// as long as ctx allows. A validation problem is a *ValidationError (or wraps tenant.ErrInvalid);
// every other error is a failure the caller should retry. A critical event whose inline
// delivery fails is an error and nothing is stored, so the retry delivers it.
func (s *Service) Submit(ctx context.Context, req Request) (Result, error) {
	evt, err := buildEvent(req)
	if err != nil {
		return Result{}, err
	}
	unlock, err := s.locks.lock(ctx, evt.ID)
	if err != nil {
		return Result{}, fmt.Errorf("wait for an earlier request with the same key: %w", err)
	}
	defer unlock()

	out, err := s.pipeline.Handle(ctx, evt)
	switch {
	case err == nil:
		return Result{ID: evt.ID, AttentionClass: out.AttentionClass, DecisionStatus: statusOf(out)}, nil
	case errors.Is(err, pipeline.ErrDuplicateDelivery):
		return s.duplicate(ctx, evt)
	}
	return Result{}, fmt.Errorf("process notification: %w", err)
}

func (s *Service) duplicate(ctx context.Context, evt event.Event) (Result, error) {
	if s.decisions == nil {
		return Result{ID: evt.ID, Duplicate: true}, nil
	}
	d, found, err := s.decisions.TenantDecision(ctx, evt.TenantID, evt.ID)
	if err != nil {
		return Result{}, fmt.Errorf("read the first decision: %w", err)
	}
	if !found {
		return Result{}, ErrNotVisibleYet
	}
	return Result{ID: evt.ID, Duplicate: true, AttentionClass: d.AttentionClass, DecisionStatus: d.Status}, nil
}

func statusOf(e event.Event) string {
	if e.DecisionState == nil {
		return ""
	}
	return e.DecisionState.Status
}

// buildEvent validates req and makes the event the pipeline is given. The payload is copied, so
// the caller's map is never changed, and priorityHint is added to it as an input rules may match.
func buildEvent(req Request) (event.Event, error) {
	r, err := normalise(req)
	if err != nil {
		return event.Event{}, err
	}
	payload := make(map[string]interface{}, len(r.Payload)+1)
	for k, v := range r.Payload {
		payload[k] = v
	}
	if r.PriorityHint != "" {
		payload[payloadPriorityHint] = r.PriorityHint
	}
	return event.Event{
		ID:             tenant.EventID(r.TenantID, r.IdempotencyKey),
		Source:         r.Source,
		EventType:      r.EventType,
		Payload:        payload,
		TenantID:       r.TenantID,
		RecipientID:    r.UserID,
		IdempotencyKey: r.IdempotencyKey,
		Title:          r.Title,
		Body:           r.Body,
		// Copied so the pipeline never shares the caller's slice.
		RequestedChannels: append([]string(nil), r.Channels...),
	}, nil
}
