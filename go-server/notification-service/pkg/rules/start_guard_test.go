package rules

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// TestAStartRepairsAWeakenedStoredLockedRule proves that the rules file wins for locked rules.
func TestAStartRepairsAWeakenedStoredLockedRule(t *testing.T) {
	for name, list := range suspectLists(policy.DefaultRules()) {
		if name == "missing" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			store := NewMemoryStore()
			if err := store.Replace(context.Background(), list); err != nil {
				t.Fatal(err)
			}
			engine := policy.NewEngine(nil)
			if _, err := NewService(context.Background(), store, engine, policy.DefaultRules()); err != nil {
				t.Fatal(err)
			}
			got, _ := store.List(context.Background())
			want := policy.DefaultRules()[0]
			if got[0].ID != want.ID || !got[0].Locked || !sameEffect(got[0], want) {
				t.Fatalf("the stored locked rule is not the seed rule: %+v", got[0])
			}
			if c := classOf(&countingApplier{Engine: engine}, "github", "security_advisory"); c != event.AttentionCritical {
				t.Fatalf("class after the start: %s, want critical", c)
			}
			if len(got) != len(list) {
				t.Fatalf("rule count changed from %d to %d", len(list), len(got))
			}
		})
	}
}

func TestAStartKeepsAnUnknownStoredLockedRule(t *testing.T) {
	custom := policy.Rule{ID: "c1", Name: "custom-locked", Locked: true,
		When: policy.RuleCondition{Source: "ci"}, Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical}}
	store := NewMemoryStore()
	_ = store.Replace(context.Background(), append([]policy.Rule{custom}, policy.DefaultRules()...))
	if _, err := NewService(context.Background(), store, policy.NewEngine(nil), policy.DefaultRules()); err != nil {
		t.Fatal(err)
	}
	got, _ := store.List(context.Background())
	if len(got) != 3 || got[0].Name != "github-security-advisory" || got[1].ID != "c1" {
		t.Fatalf("seed rule first, custom locked rule kept after it; got %+v", got)
	}
}

func TestAStartSetsTheLockedOrderFromTheSeed(t *testing.T) {
	a := policy.Rule{ID: "a", Name: "a", Locked: true, When: policy.RuleCondition{Source: "x"}, Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical}}
	b := policy.Rule{ID: "b", Name: "b", Locked: true, When: policy.RuleCondition{Source: "y"}, Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical}}
	store := NewMemoryStore()
	_ = store.Replace(context.Background(), []policy.Rule{b, a})
	if _, err := NewService(context.Background(), store, policy.NewEngine(nil), []policy.Rule{a, b}); err != nil {
		t.Fatal(err)
	}
	got, _ := store.List(context.Background())
	if got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("locked order: %s, %s; want a, b", got[0].ID, got[1].ID)
	}
}

func TestAStartLogsTheRepairWithoutTheRuleBody(t *testing.T) {
	store := NewMemoryStore()
	weak := suspectLists(policy.DefaultRules())["weakened"]
	_ = store.Replace(context.Background(), weak)
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	if _, err := NewService(context.Background(), store, policy.NewEngine(nil), policy.DefaultRules()); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "rule=github-security-advisory") {
		t.Fatalf("no warning with the rule name: %q", out)
	}
	if strings.Contains(out, "security vulnerability detected") {
		t.Fatalf("the log holds a rule body: %q", out)
	}
}

func TestAStartWithAnIntactStoreWritesNothing(t *testing.T) {
	store := &writeCountingStore{sharedStore: &sharedStore{MemoryStore: NewMemoryStore()}}
	replica(t, store)
	first := store.written()
	replica(t, store)
	if store.written() != first {
		t.Fatalf("the second start wrote the store")
	}
}

func TestAStartDropsADuplicateOfALockedSeedRule(t *testing.T) {
	dup := policy.DefaultRules()[0]
	dup.ID = "dup"
	dup.Then.AttentionClass = event.AttentionBackground
	store := NewMemoryStore()
	_ = store.Replace(context.Background(), []policy.Rule{policy.DefaultRules()[0], dup})
	engine := policy.NewEngine(nil)
	if _, err := NewService(context.Background(), store, engine, policy.DefaultRules()); err != nil {
		t.Fatal(err)
	}
	got, _ := store.List(context.Background())
	if len(got) != 1 || got[0].ID != "builtin-security-advisory" {
		t.Fatalf("the duplicate stays: %+v", got)
	}
}
