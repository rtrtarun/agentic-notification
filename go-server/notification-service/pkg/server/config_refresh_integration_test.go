//go:build integration

package server

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/overrides"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/preferences"
)

// Two services on one database: what one replica changes, the other applies within the interval.
func TestConfigurationChangedOnOneReplicaIsAppliedOnAnother(t *testing.T) {
	_, url := dbtest.OpenIsolatedURL(t)
	ctx, cancel := context.WithCancel(context.Background())
	var background sync.WaitGroup
	replica := func() *Server {
		s, err := NewServer(context.Background(), &config.Config{DatabaseURL: url, ConfigRefreshInterval: 20 * time.Millisecond}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.closeAll() })
		return s
	}
	a, b := replica(), replica()
	b.keepConfigFresh(ctx, &background)
	t.Cleanup(func() { cancel(); background.Wait() })

	if _, err := a.rules.Create(ctx, policy.Rule{
		Name: "deploys",
		When: policy.RuleCondition{Source: "ci", EventType: "deploy_failed"},
		Then: policy.RuleOutcome{AttentionClass: event.AttentionCritical},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.overrides.Upsert(ctx, overrides.Override{Mode: overrides.ModeNever, Source: "gitlab", CreatedBy: "ann"}); err != nil {
		t.Fatal(err)
	}
	prefs := preferences.Default()
	prefs.MutedSources = []string{"jira"}
	if _, err := a.preferences.Update(ctx, prefs); err != nil {
		t.Fatal(err)
	}

	applied := func() bool {
		decision, ok := b.policyEngine.Evaluate(event.Event{Source: "ci", EventType: "deploy_failed"})
		_, never := b.overrides.Decide(event.Event{Source: "gitlab", AttentionClass: event.AttentionStandard})
		_, muted := b.preferences.Decide(event.Event{Source: "jira", AttentionClass: event.AttentionStandard})
		return ok && decision.AttentionClass == event.AttentionCritical && never && muted
	}
	deadline := time.After(10 * time.Second)
	for !applied() {
		select {
		case <-deadline:
			t.Fatal("the other replica did not apply every change")
		case <-time.After(5 * time.Millisecond):
		}
	}
}
