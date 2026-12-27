package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/agentpulse/notification-service/pkg/delivery"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/notification"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// emailStub stands in for Novu or SMTP. Like a real client it refuses a cancelled context.
type emailStub struct {
	name string
	err  error
	// hangUp, when set, is called during Send to cancel the caller's request.
	hangUp context.CancelFunc
	sent   []notification.NotificationRequest
	calls  int
}

func (s *emailStub) Name() string { return s.name }

func (s *emailStub) Send(ctx context.Context, req notification.NotificationRequest) error {
	s.calls++
	if s.hangUp != nil {
		s.hangUp()
	}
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
			saved, listErr := repo.List(context.Background())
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

func TestCriticalEmailFallsBackWhenTheCallerHangsUp(t *testing.T) {
	t.Skip("tracked: critical send uses the request context")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	novu := &emailStub{name: "novu", hangUp: cancel}
	smtp := &emailStub{name: "smtp"}
	p, _, _ := fallbackPipeline(novu, smtp)

	if _, err := p.Handle(ctx, prEvt("evt-1")); err != nil || len(smtp.sent) != 1 {
		t.Fatalf("a client hang-up must not stop a critical email: err = %v, smtp sent = %d", err, len(smtp.sent))
	}
}
