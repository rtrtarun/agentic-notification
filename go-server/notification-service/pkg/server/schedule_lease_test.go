package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/attention"
	"github.com/agentpulse/notification-service/pkg/schedule"
	"github.com/agentpulse/notification-service/pkg/sms"
)

func TestManualDigestAnswers409WhileOneIsBeingMade(t *testing.T) {
	s := newDeliveryServer(t, nil)
	starEvents(s, 2)
	release, ok, err := schedule.Take(context.Background(), s.leases, schedule.DigestWorkspace, time.Minute, 0)
	if err != nil || !ok {
		t.Fatalf("take = %v %v", ok, err)
	}
	rr := call(s, http.MethodPost, "/api/digests/generate", "", withKey)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), attention.ErrDigestInProgress.Error()) {
		t.Fatalf("generate = %d %s", rr.Code, rr.Body.String())
	}

	// A digest lease that a caller holds has no effect on a critical event.
	mock := s.smsGateway.(*sms.Mock)
	if got := webhook(s, "security_advisory", "sec-held", securityPayload); got.Code != http.StatusAccepted || len(mock.Sent()) != 1 {
		t.Fatalf("critical = %d %s, sent %d", got.Code, got.Body.String(), len(mock.Sent()))
	}

	if err := release(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if rr := call(s, http.MethodPost, "/api/digests/generate", "", withKey); rr.Code != http.StatusCreated {
		t.Fatalf("after release = %d %s", rr.Code, rr.Body.String())
	}
}

type downLeases struct{}

func (downLeases) Acquire(context.Context, string, string, time.Duration, time.Duration) (bool, error) {
	return false, errors.New("lease table down")
}
func (downLeases) Release(context.Context, string, string) error { return nil }

func TestALeaseStoreFailureDoesNotAffectIngestionOrCriticalDelivery(t *testing.T) {
	s := newDeliveryServer(t, nil)
	s.leases = downLeases{}
	s.digests.WithLeases(downLeases{})
	mock := s.smsGateway.(*sms.Mock)

	if got := webhook(s, "security_advisory", "sec-down", securityPayload); got.Code != http.StatusAccepted || len(mock.Sent()) != 1 {
		t.Fatalf("critical = %d %s, sent %d", got.Code, got.Body.String(), len(mock.Sent()))
	}
	if got := webhook(s, "pull_request", "pr-down", prPayload); got.Code != http.StatusAccepted {
		t.Fatalf("standard = %d %s", got.Code, got.Body.String())
	}
	if rr := call(s, http.MethodPost, "/api/digests/generate", "", withKey); rr.Code != http.StatusInternalServerError {
		t.Fatalf("generate = %d %s", rr.Code, rr.Body.String())
	}
}

func TestRetentionDoesNotPurgeWithoutItsLease(t *testing.T) {
	leases := schedule.NewMemoryStore()
	if _, ok, err := schedule.Take(context.Background(), leases, schedule.Retention, time.Minute, 0); !ok || err != nil {
		t.Fatalf("take = %v %v", ok, err)
	}
	for name, store := range map[string]schedule.Store{"held": leases, "down": downLeases{}} {
		s := newDeliveryServer(t, nil)
		s.leases, s.cfg.EventRetention = store, time.Hour
		purger := &fakePurger{}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		s.runRetention(ctx, purger)
		cancel()
		if purger.calls() != 0 {
			t.Errorf("%s: purged without the lease", name)
		}
	}
}
