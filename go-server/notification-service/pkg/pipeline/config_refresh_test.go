package pipeline

import (
	"context"
	"errors"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/rules"
)

// brokenRuleStore serves the stored rules until broken, then what it is told to.
type brokenRuleStore struct {
	*rules.MemoryStore
	broken bool
	err    error
}

func (b *brokenRuleStore) List(ctx context.Context) ([]policy.Rule, error) {
	if b.broken {
		return nil, b.err
	}
	return b.MemoryStore.List(ctx)
}

func TestACriticalEventIsStillDeliveredInlineAfterABadRuleReload(t *testing.T) {
	cases := map[string]error{"store failure": errors.New("down"), "empty result": nil}
	for name, storeErr := range cases {
		t.Run(name, func(t *testing.T) {
			p, _, provider := newTestPipeline(nil)
			store := &brokenRuleStore{MemoryStore: rules.NewMemoryStore()}
			svc, err := rules.NewService(context.Background(), store, p.policyEngine, policy.DefaultRules())
			if err != nil {
				t.Fatal(err)
			}
			store.broken, store.err = true, storeErr
			if _, err := svc.Refresh(context.Background()); err == nil {
				t.Fatal("the reload must fail")
			}
			res, err := p.Handle(context.Background(), event.Event{ID: "c1", Source: "github", EventType: "security_advisory"})
			if err != nil {
				t.Fatal(err)
			}
			if res.AttentionClass != event.AttentionCritical || res.DecisionState.Status != event.DecisionSent {
				t.Fatalf("class %s status %s", res.AttentionClass, res.DecisionState.Status)
			}
			if len(provider.sent) != 1 {
				t.Fatalf("sent %d, want one inline delivery", len(provider.sent))
			}
		})
	}
}
