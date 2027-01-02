package pipeline

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/dedup"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/overrides"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/preferences"
	"github.com/agentpulse/notification-service/pkg/rules"
)

// brokenRuleStore serves the stored rules until broken, then what it is told to.
type brokenRuleStore struct {
	*rules.MemoryStore
	broken bool
	list   []policy.Rule
	err    error
}

func (b *brokenRuleStore) List(ctx context.Context) ([]policy.Rule, error) {
	if b.broken {
		return append([]policy.Rule(nil), b.list...), b.err
	}
	return b.MemoryStore.List(ctx)
}

var reloadAdvisory = event.Event{ID: "c1", Source: "github", EventType: "security_advisory"}

// mustSendInline handles the critical event and checks that it was sent once, inline.
func mustSendInline(t *testing.T, p *Pipeline, provider *recordingProvider) {
	t.Helper()
	res, err := p.Handle(context.Background(), reloadAdvisory)
	if err != nil {
		t.Fatal(err)
	}
	if res.AttentionClass != event.AttentionCritical || res.DecisionState.Status != event.DecisionSent {
		t.Fatalf("class %s status %s", res.AttentionClass, res.DecisionState.Status)
	}
	if len(provider.sent) != 1 {
		t.Fatalf("sent %d, want one inline delivery", len(provider.sent))
	}
}

func TestACriticalEventIsStillDeliveredInlineAfterABadRuleReload(t *testing.T) {
	unlocked, disabled, weakened := policy.DefaultRules(), policy.DefaultRules(), policy.DefaultRules()
	unlocked[0].Locked = false
	disabled[0].Disabled = true
	weakened[0].Then.AttentionClass = event.AttentionBackground
	cases := map[string]struct {
		list []policy.Rule
		err  error
	}{
		"store failure": {err: errors.New("down")},
		"empty result":  {},
		"unlocked":      {list: unlocked},
		"disabled":      {list: disabled},
		"weakened":      {list: weakened},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			p, _, provider := newTestPipeline(nil)
			store := &brokenRuleStore{MemoryStore: rules.NewMemoryStore()}
			svc, err := rules.NewService(context.Background(), store, p.policyEngine, policy.DefaultRules())
			if err != nil {
				t.Fatal(err)
			}
			store.broken, store.list, store.err = true, tt.list, tt.err
			if _, err := svc.Refresh(context.Background()); err == nil {
				t.Fatal("the reload must fail")
			}
			mustSendInline(t, p, provider)
		})
	}
}

// A refused local save (milestone 48c-2) must leave critical routing and inline delivery as they were.
func TestACriticalEventIsStillDeliveredInlineAfterARefusedRuleSave(t *testing.T) {
	p, _, provider := newTestPipeline(nil)
	store := &brokenRuleStore{MemoryStore: rules.NewMemoryStore()}
	svc, err := rules.NewService(context.Background(), store, p.policyEngine, policy.DefaultRules())
	if err != nil {
		t.Fatal(err)
	}
	store.broken, store.list = true, policy.DefaultRules()[1:]
	broad := policy.Rule{Name: "quiet github", When: policy.RuleCondition{Source: "github"},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionBackground}}
	if _, err := svc.Create(context.Background(), broad); !errors.Is(err, rules.ErrSuspectRules) {
		t.Fatalf("err = %v, want ErrSuspectRules", err)
	}
	mustSendInline(t, p, provider)
}

func TestACriticalEventIgnoresReloadedOverridesAndPreferences(t *testing.T) {
	ctx := context.Background()
	ovStore, prefStore := overrides.NewMemoryStore(), preferences.NewMemoryStore()
	ovA, errA := overrides.NewService(ctx, ovStore)
	ovB, errB := overrides.NewService(ctx, ovStore)
	prefA, errC := preferences.NewService(ctx, prefStore)
	prefB, errD := preferences.NewService(ctx, prefStore)
	if err := errors.Join(errA, errB, errC, errD); err != nil {
		t.Fatal(err)
	}
	if _, err := ovA.Upsert(ctx, overrides.Override{Mode: overrides.ModeNever, Source: "github", CreatedBy: "ann"}); err != nil {
		t.Fatal(err)
	}
	muted := preferences.Default()
	muted.MutedSources = []string{"github"}
	if _, err := prefA.Update(ctx, muted); err != nil {
		t.Fatal(err)
	}
	for _, refresh := range []func(context.Context) (bool, error){ovB.Refresh, prefB.Refresh} {
		if changed, err := refresh(ctx); err != nil || !changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
	}
	p, _, provider := newTestPipeline(policy.DefaultRules())
	p.WithOverrides(ovB).WithPreferences(prefB).WithAsyncAttention()
	mustSendInline(t, p, provider)
}

// hang blocks a store read, ignoring its context, until the test releases it.
type hang struct {
	armed            atomic.Bool
	entered, release chan struct{}
}

func (h *hang) wait() {
	if h.armed.Load() {
		h.entered <- struct{}{}
		<-h.release
	}
}

type hungRules struct {
	*rules.MemoryStore
	*hang
}

func (s hungRules) List(ctx context.Context) ([]policy.Rule, error) {
	s.wait()
	return s.MemoryStore.List(ctx)
}

type hungOverrides struct {
	*overrides.MemoryStore
	*hang
}

func (s hungOverrides) Load(ctx context.Context) ([]overrides.Override, error) {
	s.wait()
	return s.MemoryStore.Load(ctx)
}

type hungPrefs struct {
	*preferences.MemoryStore
	*hang
}

func (s hungPrefs) Load(ctx context.Context) (preferences.Preferences, bool, error) {
	s.wait()
	return s.MemoryStore.Load(ctx)
}

func TestAHungReloadDoesNotDelayACriticalSend(t *testing.T) {
	ctx := context.Background()
	h := &hang{entered: make(chan struct{}, 3), release: make(chan struct{})}
	p, _, provider := newTestPipeline(nil)
	ruleSvc, errA := rules.NewService(ctx, hungRules{rules.NewMemoryStore(), h}, p.policyEngine, policy.DefaultRules())
	ov, errB := overrides.NewService(ctx, hungOverrides{overrides.NewMemoryStore(), h})
	prefs, errC := preferences.NewService(ctx, hungPrefs{preferences.NewMemoryStore(), h})
	if err := errors.Join(errA, errB, errC); err != nil {
		t.Fatal(err)
	}
	p.WithOverrides(ov).WithPreferences(prefs)
	h.armed.Store(true)
	var reloads sync.WaitGroup
	for _, refresh := range []func(context.Context) (bool, error){ruleSvc.Refresh, ov.Refresh, prefs.Refresh} {
		reloads.Add(1)
		go func(refresh func(context.Context) (bool, error)) {
			defer reloads.Done()
			_, _ = refresh(ctx)
		}(refresh)
	}
	defer func() { close(h.release); reloads.Wait() }()
	for i := 0; i < 3; i++ {
		<-h.entered
	}

	done := make(chan struct{})
	go func() { defer close(done); mustSendInlineAsync(t, p, provider) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a hung reload delayed a critical send")
	}
}

// mustSendInlineAsync is mustSendInline for another goroutine, where Fatal must not be called.
func mustSendInlineAsync(t *testing.T, p *Pipeline, provider *recordingProvider) {
	res, err := p.Handle(context.Background(), reloadAdvisory)
	if err != nil || res.DecisionState.Status != event.DecisionSent || len(provider.sent) != 1 {
		t.Errorf("status %s sent %d err %v", res.DecisionState.Status, len(provider.sent), err)
	}
}

// TestACriticalEventStaysCriticalAfterARestartOverAWeakenedLockedRule proves the sacred invariant
// across a start: the stored locked rule is weakened, the rules file wins, and the critical event
// still gets class critical, is delivered inline and is not held, merged or muted.
func TestACriticalEventStaysCriticalAfterARestartOverAWeakenedLockedRule(t *testing.T) {
	p, repo, _, provider := routedPipeline(standardToSlack)
	p.WithDeduper(dedup.NewMemoryDeduper(time.Minute)).
		WithPreferences(stubPrefs{preferences.Adjustment{AttentionClass: "background", Status: event.DecisionDigest, Reason: "muted"}}).
		WithBudget(&spyBudget{refuse: true}).
		WithAsyncAttention()
	weak := policy.DefaultRules()
	weak[0].Locked = false
	weak[0].Then.AttentionClass = event.AttentionBackground
	store := rules.NewMemoryStore()
	if err := store.Replace(context.Background(), weak); err != nil {
		t.Fatal(err)
	}
	if _, err := rules.NewService(context.Background(), store, p.policyEngine, policy.DefaultRules()); err != nil {
		t.Fatal(err)
	}
	res, err := p.Handle(context.Background(), event.Event{ID: "sec", Source: "github", EventType: "security_advisory", Repository: "octo/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if res.AttentionClass != event.AttentionCritical || res.DecisionState.Status != event.DecisionSent || res.MergedInto != "" {
		t.Fatalf("critical event: class %s, %+v, merged into %q", res.AttentionClass, res.DecisionState, res.MergedInto)
	}
	if len(provider.sent) != 1 || stored(t, repo, "sec").AttentionPending {
		t.Fatalf("critical event not delivered inline: %d sends", len(provider.sent))
	}
}
