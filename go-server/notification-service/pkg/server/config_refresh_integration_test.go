//go:build integration

package server

import (
	"context"
	"net/http"
	"strings"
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

// A locked rule deleted straight from policy_rules must not let a console edit write the weakened
// list (milestone 48c-2): the edit answers 409, the table stays as it is and critical events stay inline.
func TestARuleEditAfterALockedRuleIsDeletedInTheDatabaseAnswers409(t *testing.T) {
	conn, url := dbtest.OpenIsolatedURL(t)
	s, err := NewServer(context.Background(), &config.Config{
		DatabaseURL: url, APIKey: testAPIKey, AllowUnsignedWebhooks: true, MaxBodyBytes: 1 << 20,
	}, quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.closeAll() })
	if _, err := conn.Exec(`DELETE FROM policy_rules WHERE body->>'locked' = 'true'`); err != nil {
		t.Fatal(err)
	}
	var before int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM policy_rules`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	rr := call(s, http.MethodPost, "/api/rules", `{"name":"broad","when":{"source":"github"},"then":{"attentionClass":"background"}}`, withKey)
	if rr.Code != http.StatusConflict {
		t.Fatalf("create = %d %s, want 409", rr.Code, rr.Body.String())
	}
	var after int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM policy_rules`).Scan(&after); err != nil || after != before {
		t.Fatalf("policy_rules changed from %d to %d rows (err %v)", before, after, err)
	}
	if metrics := call(s, http.MethodGet, "/metrics", "", withKey).Body.String(); !strings.Contains(metrics, "\nrules_stored_list_refused 1\n") {
		t.Fatalf("the gauge must show the refused state:\n%s", metrics)
	}
	crit := webhook(s, "security_advisory", "sec-1", securityPayload)
	if crit.Code != http.StatusAccepted || !strings.Contains(crit.Body.String(), `"attentionClass":"critical"`) || !strings.Contains(crit.Body.String(), `"status":"sent"`) {
		t.Fatalf("critical event = %d %s", crit.Code, crit.Body.String())
	}
}
