package rules

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// writeCountingStore is a shared store that counts the writes.
type writeCountingStore struct {
	*sharedStore
	mu     sync.Mutex
	writes int
}

func (w *writeCountingStore) Replace(ctx context.Context, list []policy.Rule) error {
	w.mu.Lock()
	w.writes++
	w.mu.Unlock()
	return w.sharedStore.Replace(ctx, list)
}

func (w *writeCountingStore) written() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writes
}

// extraRule is an unlocked rule that an edit can change, delete or move.
var extraRule = policy.Rule{
	ID: "x1", Name: "extra",
	When: policy.RuleCondition{Source: "ci"},
	Then: policy.RuleOutcome{AttentionClass: event.AttentionStandard, Reason: "extra"},
}

// suspectLists are stored lists that drop or weaken the locked rule in force (DefaultRules()[0]).
func suspectLists(inForce []policy.Rule) map[string][]policy.Rule {
	with := func(change func(*policy.Rule)) []policy.Rule {
		list := append(append([]policy.Rule(nil), inForce...), extraRule)
		change(&list[0])
		return list
	}
	return map[string][]policy.Rule{
		"missing":  append(append([]policy.Rule(nil), inForce[1:]...), extraRule),
		"unlocked": with(func(r *policy.Rule) { r.Locked = false }),
		"disabled": with(func(r *policy.Rule) { r.Disabled = true }),
		"weakened": with(func(r *policy.Rule) { r.Then.AttentionClass = event.AttentionBackground }),
		"narrowed": with(func(r *policy.Rule) { r.When.Repository = "none/at-all" }),
	}
}

func ids(list []policy.Rule) []string {
	out := make([]string, 0, len(list))
	for _, r := range lockedFirst(list) {
		out = append(out, r.ID)
	}
	return out
}

var edits = map[string]func(*Service, []policy.Rule) error{
	"create": func(s *Service, _ []policy.Rule) error {
		_, err := s.Create(context.Background(), deployRule)
		return err
	},
	"update": func(s *Service, _ []policy.Rule) error {
		_, err := s.Update(context.Background(), extraRule.ID, policy.Rule{Name: "extra", Then: policy.RuleOutcome{AttentionClass: event.AttentionBackground}})
		return err
	},
	"delete": func(s *Service, _ []policy.Rule) error { return s.Delete(context.Background(), extraRule.ID) },
	"reorder": func(s *Service, list []policy.Rule) error {
		return s.Reorder(context.Background(), ids(list))
	},
}

func TestASaveOverASuspectStoreIsRefused(t *testing.T) {
	for edit, run := range edits {
		for name, list := range suspectLists(policy.DefaultRules()) {
			t.Run(edit+"/"+name, func(t *testing.T) {
				store := &writeCountingStore{sharedStore: &sharedStore{MemoryStore: NewMemoryStore()}}
				s, engine := replica(t, store)
				writes, applied := store.written(), engine.count()
				store.set(nil, true, list)
				if err := run(s, list); !errors.Is(err, ErrSuspectRules) {
					t.Fatalf("err = %v, want ErrSuspectRules", err)
				}
				if store.written() != writes || engine.count() != applied {
					t.Fatalf("a refused save wrote %d and applied %d times", store.written()-writes, engine.count()-applied)
				}
				if !s.Refused() {
					t.Fatal("Refused() = false after a refused save")
				}
			})
		}
	}
}

func TestASaveOverASuspectStoreKeepsCriticalRouting(t *testing.T) {
	store := &sharedStore{MemoryStore: NewMemoryStore()}
	s, engine := replica(t, store)
	store.set(nil, true, policy.DefaultRules()[1:])
	broad := policy.Rule{Name: "quiet github", When: policy.RuleCondition{Source: "github"}, Then: policy.RuleOutcome{AttentionClass: event.AttentionBackground}}
	if _, err := s.Create(context.Background(), broad); !errors.Is(err, ErrSuspectRules) {
		t.Fatalf("err = %v", err)
	}
	if got := classOf(engine, "github", "security_advisory"); got != event.AttentionCritical {
		t.Fatalf("class = %q, want critical", got)
	}
}

func TestSaveWritesAndAppliesLockedFirst(t *testing.T) {
	store := NewMemoryStore()
	engine := &countingApplier{Engine: policy.NewEngine(nil)}
	s, err := NewService(context.Background(), store, engine, policy.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := store.List(context.Background())
	broad := policy.Rule{ID: "b1", Name: "broad", When: policy.RuleCondition{Source: "github"}, Then: policy.RuleOutcome{AttentionClass: event.AttentionBackground}}
	if err := store.Replace(context.Background(), append([]policy.Rule{broad}, stored...)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(context.Background(), deployRule); err != nil {
		t.Fatal(err)
	}
	after, _ := store.List(context.Background())
	if !after[0].Locked {
		t.Fatalf("the store holds %q first, want the locked rule", after[0].Name)
	}
	if got := classOf(engine, "github", "security_advisory"); got != event.AttentionCritical {
		t.Fatalf("class = %q, want critical at once", got)
	}
}

func TestARefusedListIsReportedOneTime(t *testing.T) {
	var logs bytes.Buffer
	store := &sharedStore{MemoryStore: NewMemoryStore()}
	s, _ := replica(t, store)
	s.WithLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	warnings := func() int { return strings.Count(logs.String(), "the stored rules are refused") }
	accepted := func() int { return strings.Count(logs.String(), "the stored rules are accepted again") }
	ctx := context.Background()

	bad := suspectLists(policy.DefaultRules())
	store.set(nil, true, bad["missing"])
	for i := 0; i < 3; i++ {
		_, _ = s.Refresh(ctx)
	}
	_, _ = s.Create(ctx, deployRule)
	if warnings() != 1 || !s.Refused() {
		t.Fatalf("warnings = %d refused = %v, want 1 and true", warnings(), s.Refused())
	}
	if !strings.Contains(logs.String(), "rule=github-security-advisory") {
		t.Fatalf("the warning must name the locked rule: %s", logs.String())
	}
	store.set(nil, true, bad["weakened"])
	_, _ = s.Refresh(ctx)
	if warnings() != 2 {
		t.Fatalf("a different list: warnings = %d, want 2", warnings())
	}
	store.set(nil, false, nil)
	if _, err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if accepted() != 1 || s.Refused() {
		t.Fatalf("repaired: accepted lines = %d refused = %v", accepted(), s.Refused())
	}
	_, _ = s.Refresh(ctx)
	if accepted() != 1 {
		t.Fatalf("the information line must be written one time, got %d", accepted())
	}
	store.set(nil, true, bad["missing"])
	_, _ = s.Refresh(ctx)
	if warnings() != 3 {
		t.Fatalf("the same bad list after a repair: warnings = %d, want 3", warnings())
	}
}

func TestUpdateAndDeleteDoNotChangeTheListTheyRead(t *testing.T) {
	for _, edit := range []string{"update", "delete"} {
		t.Run(edit, func(t *testing.T) {
			store := &sharedStore{MemoryStore: NewMemoryStore()}
			s, _ := replica(t, store)
			list := suspectLists(policy.DefaultRules())["missing"]
			store.set(nil, true, list)
			if err := edits[edit](s, list); !errors.Is(err, ErrSuspectRules) {
				t.Fatalf("err = %v", err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.refusedList != contentHash(list) {
				t.Fatal("the refused hash is not the hash of the stored list")
			}
		})
	}
}
