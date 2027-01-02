package rules

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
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

func TestGuardRefusesANewLockedRuleAboveACriticalLockedRule(t *testing.T) {
	newBroad := policy.Rule{ID: "nb", Name: "new-broad", Locked: true,
		When: policy.RuleCondition{Source: "github"},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionStandard, Reason: "broad"}}
	store := &writeCountingStore{sharedStore: &sharedStore{MemoryStore: NewMemoryStore()}}
	s, engine := orderReplica(t, store)
	writes, applied := store.written(), engine.count()
	store.set(nil, true, append([]policy.Rule{newBroad}, orderSeed()...))
	if _, err := s.Refresh(context.Background()); !errors.Is(err, ErrSuspectRules) {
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
	// A new locked rule below the rules in force is accepted.
	store.set(nil, true, append(orderSeed(), newBroad))
	if _, err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("a new locked rule below the others: %v", err)
	}
}

func TestReorderRefusesALockedRuleAfterAnUnlockedRule(t *testing.T) {
	store := NewMemoryStore()
	s, engine := orderReplica(t, store)
	made, err := s.Create(context.Background(), deployRule)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Reorder(context.Background(), []string{"crit", made.ID, "broad"})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v, want ErrInvalid", err)
	}
	if got := classOf(engine, "github", "security_advisory"); got != event.AttentionCritical {
		t.Fatalf("class = %q, want critical", got)
	}
}

func TestGuardRefusesADuplicateRuleNameInAReloadedList(t *testing.T) {
	dup := policy.Rule{ID: "d1", Name: "CRIT", When: policy.RuleCondition{Source: "ci"},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionBackground}}
	for name, list := range map[string][]policy.Rule{
		"last":   append(orderSeed(), dup),
		"middle": {orderSeed()[0], dup, orderSeed()[1]},
	} {
		t.Run(name, func(t *testing.T) {
			store := &sharedStore{MemoryStore: NewMemoryStore()}
			s, engine := orderReplica(t, store)
			store.set(nil, true, list)
			if _, err := s.Refresh(context.Background()); !errors.Is(err, ErrSuspectRules) {
				t.Fatalf("err = %v, want ErrSuspectRules", err)
			}
			if !s.Refused() {
				t.Fatal("Refused() = false")
			}
			if got := classOf(engine, "github", "security_advisory"); got != event.AttentionCritical {
				t.Fatalf("class = %q, want critical", got)
			}
		})
	}
}

func TestAStartWarnsWhenTheFilePutsALockedRuleBeforeACriticalOne(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	bad := []policy.Rule{orderSeed()[1], orderSeed()[0]}
	s, err := NewService(context.Background(), NewMemoryStore(), policy.NewEngine(nil), bad)
	if err != nil || s == nil {
		t.Fatalf("a bad seed order must not stop the start: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "rule=broad") {
		t.Fatalf("no warning with the rule name: %q", out)
	}
	if strings.Contains(out, "broad reason") {
		t.Fatalf("the log holds a rule body: %q", out)
	}
	buf.Reset()
	if _, err := NewService(context.Background(), NewMemoryStore(), policy.NewEngine(nil), orderSeed()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "level=WARN") {
		t.Fatalf("a good seed order gave a warning: %q", buf.String())
	}
}
