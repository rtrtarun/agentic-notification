package event

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// agentContract holds what every repository must do for AgentActivity (milestone 50b). It needs an
// empty store. It runs on the memory repository always and on PostgreSQL in the integration test.
func agentContract(t *testing.T, r Repository) {
	t.Helper()
	ctx := context.Background()
	since := queryBase.Add(-24 * time.Hour)

	if got, err := r.AgentActivity(ctx, DefaultTenant, "", since); err != nil || len(got) != 0 {
		t.Fatalf("empty store: %+v, %v", got, err)
	}

	step := func(id, tenantID, agent, typ, class string, at time.Time) Event {
		return Event{ID: id, Source: "agent", EventType: typ, AgentName: agent, TenantID: tenantID, AttentionClass: class, CreatedAt: at, Payload: map[string]any{}}
	}
	old, newest := queryBase.Add(-72*time.Hour), queryBase.Add(time.Second)
	for _, e := range []Event{
		step("a-1", "", "bot", "tool.call.failed", AttentionBackground, old),
		step("a-2", "", "bot", "Tool.Call.FAILED", AttentionBackground, queryBase),
		step("a-3", "", "bot", "deploy_failed", AttentionCritical, queryBase),
		step("a-4", "", "bot", "agent.error", AttentionStandard, queryBase),
		step("a-5", "", "bot", "build.failure", AttentionStandard, queryBase),
		step("a-6", "", "bot", "failed.not", AttentionStandard, newest),
		step("a-7", "", "Old", "agent.plan", AttentionCritical, old),
		step("a-8", "", "edge", "agent.plan", AttentionCritical, since),
		step("a-9", "", "edge", "agent.plan", AttentionBackground, queryBase),
		step("a-10", "", "", "agent.plan", AttentionStandard, queryBase),
		step("a-11", "org-b", "bot", "agent.error", AttentionCritical, newest.Add(time.Hour)),
		step("a-12", "org-b", "theirs", "agent.plan", AttentionStandard, queryBase),
	} {
		if err := r.Save(ctx, e); err != nil {
			t.Fatalf("save %s: %v", e.ID, err)
		}
	}

	check := func(tenantID, name string, want []AgentActivity) {
		t.Helper()
		got, err := r.AgentActivity(ctx, tenantID, name, since)
		if err != nil {
			t.Fatal(err)
		}
		for i := range got {
			got[i].LastSeenAt = got[i].LastSeenAt.UTC()
		}
		if !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
			t.Errorf("tenant %q, name %q:\n got %+v\nwant %+v", tenantID, name, got, want)
		}
	}
	bot := AgentActivity{Name: "bot", LastSeenAt: newest, Steps: 5, Failures: 4, WorstClass: AttentionCritical}
	// Byte order: "Old" comes before "bot". "edge" has a step at exactly since, which does not count.
	check(DefaultTenant, "", []AgentActivity{
		{Name: "Old", LastSeenAt: old},
		bot,
		{Name: "edge", LastSeenAt: queryBase, Steps: 1, WorstClass: AttentionBackground},
	})
	check(DefaultTenant, "bot", []AgentActivity{bot})
	check(DefaultTenant, "theirs", nil)
	check(DefaultTenant, "nobody", nil)
	check(DefaultTenant, "a\x00b", nil)
	check("org-b", "", []AgentActivity{
		{Name: "bot", LastSeenAt: newest.Add(time.Hour), Steps: 1, Failures: 1, WorstClass: AttentionCritical},
		{Name: "theirs", LastSeenAt: queryBase, Steps: 1, WorstClass: AttentionStandard},
	})
}

func TestMemoryAgentContract(t *testing.T) {
	agentContract(t, NewInMemoryRepository())
}
