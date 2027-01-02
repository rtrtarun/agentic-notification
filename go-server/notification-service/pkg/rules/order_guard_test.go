package rules

import (
	"context"
	"errors"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// orderSeed has a locked critical rule and a broader locked standard rule below it.
// If the two swap, the standard rule matches first and demotes a critical event.
func orderSeed() []policy.Rule {
	return []policy.Rule{
		{ID: "crit", Name: "crit", Locked: true,
			When: policy.RuleCondition{Source: "github", EventType: "security_advisory"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical, Reason: "security"}},
		{ID: "broad", Name: "broad", Locked: true,
			When: policy.RuleCondition{Source: "github"},
			Then: policy.RuleOutcome{AttentionClass: event.AttentionStandard, Reason: "broad"}},
	}
}

func orderReplica(t *testing.T, store Store) (*Service, *countingApplier) {
	t.Helper()
	engine := &countingApplier{Engine: policy.NewEngine(nil)}
	s, err := NewService(context.Background(), store, engine, orderSeed())
	if err != nil {
		t.Fatal(err)
	}
	return s, engine
}

func TestReorderRefusesASwapOfLockedRules(t *testing.T) {
	store := &writeCountingStore{sharedStore: &sharedStore{MemoryStore: NewMemoryStore()}}
	s, engine := orderReplica(t, store)
	writes, applied := store.written(), engine.count()
	err := s.Reorder(context.Background(), []string{"broad", "crit"})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if store.written() != writes || engine.count() != applied {
		t.Fatal("a refused swap wrote or applied a list")
	}
	if got := classOf(engine, "github", "security_advisory"); got != event.AttentionCritical {
		t.Fatalf("class = %q, want critical", got)
	}
}

func TestReorderKeepsTheSameLockedOrder(t *testing.T) {
	store := NewMemoryStore()
	s, _ := orderReplica(t, store)
	if _, err := s.Create(context.Background(), deployRule); err != nil {
		t.Fatal(err)
	}
	list, _ := store.List(context.Background())
	if err := s.Reorder(context.Background(), []string{list[0].ID, list[1].ID, list[2].ID}); err != nil {
		t.Fatalf("same order: %v", err)
	}
}

func TestGuardRefusesAStoredListWithLockedRulesInAnotherOrder(t *testing.T) {
	swapped := []policy.Rule{orderSeed()[1], orderSeed()[0]}
	for name, run := range map[string]func(*Service) error{
		"reload": func(s *Service) error { _, err := s.Refresh(context.Background()); return err },
		"save": func(s *Service) error {
			_, err := s.Create(context.Background(), deployRule)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := &writeCountingStore{sharedStore: &sharedStore{MemoryStore: NewMemoryStore()}}
			s, engine := orderReplica(t, store)
			writes, applied := store.written(), engine.count()
			store.set(nil, true, swapped)
			if err := run(s); !errors.Is(err, ErrSuspectRules) {
				t.Fatalf("err = %v, want ErrSuspectRules", err)
			}
			if !s.Refused() {
				t.Fatal("Refused() = false")
			}
			if store.written() != writes || engine.count() != applied {
				t.Fatal("a refused list was written or applied")
			}
			if got := classOf(engine, "github", "security_advisory"); got != event.AttentionCritical {
				t.Fatalf("class = %q, want critical", got)
			}
		})
	}
}

func TestACriticalEventKeepsItsClassWithABroadLockedStandardRule(t *testing.T) {
	store := NewMemoryStore()
	_, engine := orderReplica(t, store)
	if got := classOf(engine, "github", "security_advisory"); got != event.AttentionCritical {
		t.Fatalf("class = %q, want critical", got)
	}
	if got := classOf(engine, "github", "push"); got != event.AttentionStandard {
		t.Fatalf("other event class = %q, want standard", got)
	}
}
