package event

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// The agent statements read events_agent_idx (tenant_id, agent_name, created_at). "seen" gives the
// last time of each agent from all events. "recent" counts only the events after $2. The failure
// pattern is the same as IsFailureType, and the class numbers are the same as classRank.
const (
	agentActivityHead = `SELECT seen.agent_name, seen.last_at, COALESCE(recent.steps, 0), COALESCE(recent.failures, 0), COALESCE(recent.worst, 0)
	FROM (SELECT agent_name, MAX(created_at) AS last_at FROM events
		WHERE tenant_id = $1 AND agent_name IS NOT NULL AND agent_name <> ''`
	agentActivityMiddle = `
		GROUP BY agent_name) seen
	LEFT JOIN (SELECT agent_name, COUNT(*) AS steps,
			COUNT(*) FILTER (WHERE LOWER(event_type) ~ '(\.failed|\.failure|\.error|_failed)$') AS failures,
			MAX(CASE attention_class WHEN 'critical' THEN 3 WHEN 'standard' THEN 2 ELSE 1 END) AS worst
		FROM events
		WHERE tenant_id = $1 AND agent_name IS NOT NULL AND agent_name <> '' AND created_at > $2`
	agentActivityTail = `
		GROUP BY agent_name) recent ON recent.agent_name = seen.agent_name
	ORDER BY seen.agent_name COLLATE "C"`
	agentNameFilter = ` AND agent_name = $3`

	agentActivityAllQuery = agentActivityHead + agentActivityMiddle + agentActivityTail
	agentActivityOneQuery = agentActivityHead + agentNameFilter + agentActivityMiddle + agentNameFilter + agentActivityTail
)

// AgentActivity implements AgentReader.
func (r *PostgresRepository) AgentActivity(ctx context.Context, tenantID, name string, since time.Time) ([]AgentActivity, error) {
	var (
		rows *sql.Rows
		err  error
	)
	switch {
	case name == "":
		rows, err = r.queryer.QueryContext(ctx, agentActivityAllQuery, tenantID, since)
	case len(uniqueStorable([]string{name})) == 0:
		// PostgreSQL cannot hold this text, so no event has this name.
		return nil, ctx.Err()
	default:
		rows, err = r.queryer.QueryContext(ctx, agentActivityOneQuery, tenantID, since, name)
	}
	if err != nil {
		return nil, fmt.Errorf("read agent activity: %w", err)
	}
	defer rows.Close()
	var out []AgentActivity
	for rows.Next() {
		var (
			a     AgentActivity
			worst int
		)
		if err := rows.Scan(&a.Name, &a.LastSeenAt, &a.Steps, &a.Failures, &worst); err != nil {
			return nil, fmt.Errorf("read agent activity: %w", err)
		}
		a.WorstClass = rankClass(worst)
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read agent activity: %w", err)
	}
	return out, nil
}
