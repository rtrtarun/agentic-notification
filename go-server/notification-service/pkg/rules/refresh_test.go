package rules

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// sharedStore is one store that two services use, with a switch to make reads fail or lie.
type sharedStore struct {
	*MemoryStore
	mu       sync.Mutex
	err      error
	override []policy.Rule
	lie      bool
}

func (s *sharedStore) List(ctx context.Context) ([]policy.Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	if s.lie {
		return append([]policy.Rule(nil), s.override...), nil
	}
	return s.MemoryStore.List(ctx)
}

func (s *sharedStore) set(err error, lie bool, list []policy.Rule) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err, s.lie, s.override = err, lie, list
}

// countingApplier counts how often the rules are handed over.
type countingApplier struct {
	*policy.Engine
	mu    sync.Mutex
	calls int
}

func (c *countingApplier) SetRules(r []policy.Rule) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	c.Engine.SetRules(r)
}

func (c *countingApplier) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func replica(t *testing.T, store Store) (*Service, *countingApplier) {
	t.Helper()
	a := &countingApplier{Engine: policy.NewEngine(nil)}
	s, err := NewService(context.Background(), store, a, policy.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	return s, a
}

func classOf(e *countingApplier, source, eventType string) string {
	d, _ := e.Evaluate(event.Event{Source: source, EventType: eventType})
	return d.AttentionClass
}

var deployRule = policy.Rule{
	Name: "deploys",
	When: policy.RuleCondition{Source: "ci", EventType: "deploy_failed"},
	Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical},
}

func TestARuleChangeOnOneReplicaReachesAnotherWithinTheInterval(t *testing.T) {
	store := &sharedStore{MemoryStore: NewMemoryStore()}
	a, engineA := replica(t, store)
	b, engineB := replica(t, store)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.KeepFresh(ctx, 5*time.Millisecond); close(done) }()
	defer func() { cancel(); <-done }()

	if _, err := a.Create(context.Background(), deployRule); err != nil {
		t.Fatal(err)
	}
	if got := classOf(engineA, "ci", "deploy_failed"); got != event.AttentionCritical {
		t.Fatalf("the replica that made the change applies it at once, got %q", got)
	}
	deadline := time.After(5 * time.Second)
	for classOf(engineB, "ci", "deploy_failed") != event.AttentionCritical {
		select {
		case <-deadline:
			t.Fatal("the other replica never applied the rule")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestRefreshSwapsOnlyWhenTheContentChanged(t *testing.T) {
	store := &sharedStore{MemoryStore: NewMemoryStore()}
	a, _ := replica(t, store)
	b, engineB := replica(t, store)
	before := engineB.count()
	if changed, err := b.Refresh(context.Background()); err != nil || changed {
		t.Fatalf("unchanged: changed=%v err=%v", changed, err)
	}
	if engineB.count() != before {
		t.Fatal("unchanged content must not be applied again")
	}
	created, err := a.Create(context.Background(), deployRule)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := b.Refresh(context.Background()); err != nil || !changed {
		t.Fatalf("after create: changed=%v err=%v", changed, err)
	}
	if err := a.Delete(context.Background(), created.ID); err != nil {
		t.Fatal(err)
	}
	if changed, err := b.Refresh(context.Background()); err != nil || !changed {
		t.Fatalf("after delete: changed=%v err=%v", changed, err)
	}
	if got := classOf(engineB, "ci", "deploy_failed"); got != "" {
		t.Fatalf("the deleted rule still applies: %q", got)
	}
}

func TestAStoreFailureKeepsTheLastGoodRules(t *testing.T) {
	store := &sharedStore{MemoryStore: NewMemoryStore()}
	s, engine := replica(t, store)
	boom := errors.New("down")
	store.set(boom, false, nil)
	if _, err := s.Refresh(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := classOf(engine, "github", "security_advisory"); got != event.AttentionCritical {
		t.Fatalf("class = %q", got)
	}
}

func TestAReloadWithoutTheLockedRulesIsIgnored(t *testing.T) {
	unlocked, disabled, weakened, narrowed := policy.DefaultRules(), policy.DefaultRules(), policy.DefaultRules(), policy.DefaultRules()
	unlocked[0].Locked = false
	disabled[0].Disabled = true
	weakened[0].Then.AttentionClass = event.AttentionBackground
	narrowed[0].When.Repository = "none/at-all"
	cases := map[string][]policy.Rule{
		"empty": nil, "locked rule missing": policy.DefaultRules()[1:], "no longer locked": unlocked,
		"disabled": disabled, "weakened": weakened, "narrowed": narrowed,
	}
	for name, list := range cases {
		t.Run(name, func(t *testing.T) {
			store := &sharedStore{MemoryStore: NewMemoryStore()}
			s, engine := replica(t, store)
			store.set(nil, true, list)
			if _, err := s.Refresh(context.Background()); !errors.Is(err, ErrSuspectRules) {
				t.Fatalf("err = %v", err)
			}
			if got := classOf(engine, "github", "security_advisory"); got != event.AttentionCritical {
				t.Fatalf("class = %q", got)
			}
		})
	}
}

// A store written by another process must not put a broad rule ahead of a locked one.
func TestRefreshKeepsLockedRulesFirst(t *testing.T) {
	store := &sharedStore{MemoryStore: NewMemoryStore()}
	s, engine := replica(t, store)
	seed := policy.DefaultRules()
	broad := policy.Rule{ID: "x", Name: "broad", Then: policy.RuleOutcome{AttentionClass: event.AttentionBackground}}
	store.set(nil, true, []policy.Rule{broad, seed[0], seed[1]})
	if _, err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := classOf(engine, "github", "security_advisory"); got != event.AttentionCritical {
		t.Fatalf("class = %q", got)
	}
}

// A number from the rules file and the same number read back from JSON must count as the same rule.
func TestALockedRuleReadBackFromJSONIsNotSuspect(t *testing.T) {
	seeded := []policy.Rule{{
		Name: "big", Locked: true,
		When: policy.RuleCondition{PayloadMatch: []policy.Predicate{{Field: "amount", Op: "gt", Value: 5}}},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical},
	}}
	read := []policy.Rule{seeded[0]}
	read[0].When.PayloadMatch = []policy.Predicate{{Field: "amount", Op: "gt", Value: float64(5)}}
	if !keepsLocked(seeded, read) {
		t.Fatal("int 5 and float 5 are the same condition")
	}
}

func TestKeepFreshWithNoIntervalDoesNothing(t *testing.T) {
	s, _ := replica(t, &sharedStore{MemoryStore: NewMemoryStore()})
	s.KeepFresh(context.Background(), 0) // returns at once
}
