package event

import (
	"context"
	"sort"
	"strings"
	"time"
)

// AgentActivity is what the stored events show about one agent (milestone 50b).
type AgentActivity struct {
	Name string
	// LastSeenAt is the creation time of the newest event of the agent, of any age.
	LastSeenAt time.Time
	// Steps counts the events of the agent that are newer than the given time.
	Steps int
	// Failures counts those steps whose event type reports a failure.
	Failures int
	// WorstClass is the most serious attention class of those steps. It is empty when there is none.
	WorstClass string
}

// AgentReader reads the agents that the events of one tenant name (milestone 50b). Repository
// embeds it.
type AgentReader interface {
	// AgentActivity returns one entry for each agent name in the events of the tenant, in the byte
	// order of the names. Steps, Failures and WorstClass count only events created after since.
	// A name that is not empty limits the answer to that agent.
	AgentActivity(ctx context.Context, tenantID, name string, since time.Time) ([]AgentActivity, error)
}

// IsFailureType reports whether an event type reports a failure, such as tool.call.failed.
func IsFailureType(eventType string) bool {
	t := strings.ToLower(eventType)
	return strings.HasSuffix(t, ".failed") || strings.HasSuffix(t, ".failure") || strings.HasSuffix(t, ".error") || strings.HasSuffix(t, "_failed")
}

// classRank orders the attention classes from the least serious to the most serious.
func classRank(class string) int {
	switch class {
	case AttentionCritical:
		return 3
	case AttentionStandard:
		return 2
	}
	return 1
}

// rankClass is the class of a rank from classRank. Rank 0 means no step, so the class is empty.
func rankClass(rank int) string {
	switch rank {
	case 3:
		return AttentionCritical
	case 2:
		return AttentionStandard
	case 1:
		return AttentionBackground
	}
	return ""
}

// AgentActivity implements AgentReader.
func (r *InMemoryRepository) AgentActivity(ctx context.Context, tenantID, name string, since time.Time) ([]AgentActivity, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	since = since.Truncate(time.Microsecond)
	found := map[string]*AgentActivity{}
	worst := map[string]int{}
	r.mu.Lock()
	for _, e := range r.events {
		owner := e.TenantID
		if owner == "" {
			owner = DefaultTenant
		}
		if owner != tenantID || e.AgentName == "" || (name != "" && e.AgentName != name) {
			continue
		}
		a := found[e.AgentName]
		if a == nil {
			a = &AgentActivity{Name: e.AgentName}
			found[e.AgentName] = a
		}
		if e.CreatedAt.After(a.LastSeenAt) {
			a.LastSeenAt = e.CreatedAt
		}
		if !e.CreatedAt.After(since) {
			continue
		}
		a.Steps++
		if IsFailureType(e.EventType) {
			a.Failures++
		}
		worst[e.AgentName] = max(worst[e.AgentName], classRank(e.AttentionClass))
	}
	r.mu.Unlock()
	out := make([]AgentActivity, 0, len(found))
	for agent, a := range found {
		a.WorstClass = rankClass(worst[agent])
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
