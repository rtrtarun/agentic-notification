package pipeline

import (
	"context"
	"errors"
	"fmt"
	"github.com/agentpulse/notification-service/pkg/event/eventtest"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// emailStub stands in for Novu or SMTP. Like a real client it refuses a cancelled context.
type emailStub struct {
	name  string
	err   error
	sent  []notification.NotificationRequest
	calls int
}

func (s *emailStub) Name() string { return s.name }

func (s *emailStub) Send(ctx context.Context, req notification.NotificationRequest) error {
	s.calls++
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.err != nil {
		return s.err
	}
	s.sent = append(s.sent, req)
	return nil
}

func fallbackPipeline(novu, smtp delivery.Provider) (*Pipeline, *event.InMemoryRepository, *delivery.MemoryStore) {
	repo := event.NewInMemoryRepository()
	store := delivery.NewMemoryStore()
	p := New(
		policy.NewEngine([]policy.Rule{criticalPRRule}),
		delivery.NewService(delivery.NewFallbackProvider(novu, smtp)),
		repo,
		Config{DefaultEmailRecipients: []string{"ops@example.com"}},
	).WithOutbox(delivery.NewOutbox(store, delivery.Targets{}, nil)).
		WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	return p, repo, store
}

func TestCriticalEmailFallsBackToSMTPWhenNovuFails(t *testing.T) {
	refused := fmt.Errorf("%w: novu refused the trigger (status 401)", delivery.ErrPermanent)
	unavailable := errors.New("novu is not accepting triggers right now (status 503)")
	smtpDown := errors.New("smtp down")

	for name, c := range map[string]struct {
		novuErr, smtpErr error
	}{
		"novu retryable, smtp delivers": {novuErr: unavailable},
		"novu permanent, smtp delivers": {novuErr: refused},
		"both fail, novu retryable":     {novuErr: unavailable, smtpErr: smtpDown},
		"both fail, novu permanent":     {novuErr: refused, smtpErr: smtpDown},
	} {
		t.Run(name, func(t *testing.T) {
			novu := &emailStub{name: "novu", err: c.novuErr}
			smtp := &emailStub{name: "smtp", err: c.smtpErr}
			p, repo, store := fallbackPipeline(novu, smtp)

			result, err := p.Handle(context.Background(), prEvt("evt-1"))

			if novu.calls != 1 || smtp.calls != 1 {
				t.Fatalf("calls before Handle returned: novu = %d, smtp = %d", novu.calls, smtp.calls)
			}
			saved, listErr := eventtest.All(context.Background(), repo)
			if listErr != nil {
				t.Fatal(listErr)
			}
			log := jobs(t, store)
			if len(log) != 1 || !log[0].Direct {
				t.Fatalf("delivery log = %+v", log)
			}
			if c.smtpErr == nil {
				if err != nil || result.DecisionState.Status != event.DecisionSent {
					t.Fatalf("err = %v, result = %+v", err, result.DecisionState)
				}
				if len(smtp.sent) != 1 || len(smtp.sent[0].EmailRecipients) != 1 {
					t.Fatalf("smtp sent = %+v", smtp.sent)
				}
				if len(saved) != 1 || log[0].Status != delivery.StatusSent {
					t.Fatalf("saved = %d, log status = %s", len(saved), log[0].Status)
				}
				return
			}
			if !errors.Is(err, smtpDown) {
				t.Fatalf("err = %v", err)
			}
			if len(saved) != 0 || log[0].Status != delivery.StatusDead {
				t.Fatalf("saved = %d, log status = %s", len(saved), log[0].Status)
			}
		})
	}
}

// Novu answers 201 also for a workflow that it does not run. A critical email must then go out
// through SMTP in the same request, and without SMTP the delivery must fail.
func TestCriticalEmailIsSentInlineWhenNovuDoesNotProcessTheTrigger(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"data":{"acknowledged":true,"status":"trigger_not_active"}}`)
	}))
	defer srv.Close()
	novu, err := delivery.NewNovuProvider(srv.URL, "k", "")
	if err != nil {
		t.Fatal(err)
	}

	smtp := &emailStub{name: "smtp"}
	p, repo, _ := fallbackPipeline(novu, smtp)
	result, err := p.Handle(context.Background(), prEvt("evt-1"))
	if err != nil || result.DecisionState.Status != event.DecisionSent || len(smtp.sent) != 1 {
		t.Fatalf("err = %v, result = %+v, smtp sends = %d", err, result.DecisionState, len(smtp.sent))
	}
	wantState(t, repo, "evt-1", event.ReservationDone)

	p, repo, store := fallbackPipeline(novu, &emailStub{name: "smtp", err: errors.New("smtp down")})
	if _, err := p.Handle(context.Background(), prEvt("evt-2")); err == nil {
		t.Fatal("a delivery that reached nobody must fail")
	}
	saved, err := eventtest.All(context.Background(), repo)
	if err != nil || len(saved) != 0 {
		t.Fatalf("saved = %d, err = %v", len(saved), err)
	}
	if log := jobs(t, store); len(log) != 1 || !log[0].Direct || log[0].Status != delivery.StatusDead {
		t.Fatalf("delivery log = %+v", log)
	}
}

// A Novu that hangs must not use the whole time of a critical delivery. With many recipients the
// Novu loop could use all of it, and then SMTP was never called.
func TestCriticalEmailReachesSMTPWhenNovuHangsForManyRecipients(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	novu, err := delivery.NewNovuProvider(srv.URL, "k", "")
	if err != nil {
		t.Fatal(err)
	}
	smtp := &emailStub{name: "smtp"}
	repo := event.NewInMemoryRepository()
	p := New(
		policy.NewEngine([]policy.Rule{criticalPRRule}),
		delivery.NewService(delivery.NewFallbackProviderWithReserve(novu, smtp, 500*time.Millisecond)),
		repo,
		Config{DefaultEmailRecipients: []string{"a@example.com", "b@example.com", "c@example.com", "d@example.com", "e@example.com", "f@example.com"}},
	).WithOutbox(delivery.NewOutbox(delivery.NewMemoryStore(), delivery.Targets{}, nil)).
		WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	p.criticalTimeout = 2 * time.Second

	result, err := p.Handle(context.Background(), prEvt("evt-many"))

	if err != nil || result.DecisionState.Status != event.DecisionSent {
		t.Fatalf("err = %v, result = %+v", err, result.DecisionState)
	}
	if len(smtp.sent) != 1 || len(smtp.sent[0].EmailRecipients) != 6 {
		t.Fatalf("smtp sends = %d, want one send to six recipients", len(smtp.sent))
	}
}
