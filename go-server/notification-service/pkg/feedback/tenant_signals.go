package feedback

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

// SignalScope names one kind of event: a source and an event type, compared without case.
type SignalScope struct {
	Source    string
	EventType string
}

// NewSignalScope lower-cases both parts, the way adjustments are matched.
func NewSignalScope(source, eventType string) SignalScope {
	return SignalScope{Source: strings.ToLower(source), EventType: strings.ToLower(eventType)}
}

// SignalCounts is what a tenant's people did with one kind of event, in counts. It never holds
// a person's id: People is a number.
type SignalCounts struct {
	// Positive counts opened and acted signals.
	Positive int
	// Negative counts dismissed and muted signals.
	Negative int
	// Snoozed counts snoozed signals.
	Snoozed int
	// Signals counts every signal of the five.
	Signals int
	// People is the number of distinct people behind the signals.
	People int
}

func positiveSignal(action string) bool { return action == SignalOpened || action == SignalActed }
func negativeSignal(action string) bool { return action == SignalDismissed || action == SignalMuted }

// TenantSignalCounter counts a tenant's attributed signals. It is a stored, counted fact
// about the tenant's own events and never an input to routing.
type TenantSignalCounter struct {
	store  TenantStore
	events TenantEvents
}

// NewTenantSignalCounter builds the counter over any TenantStore. It counts the way the SQL of
// PostgresStore.CountTenantSignals does, and is used with the memory store.
func NewTenantSignalCounter(store TenantStore, events TenantEvents) *TenantSignalCounter {
	return &TenantSignalCounter{store: store, events: events}
}

// CountTenantSignals counts, per source and event type, the tenant's signals since the given
// time about its own non-critical events. A signal with no event, or whose event is gone or
// critical, is left out.
func (c *TenantSignalCounter) CountTenantSignals(ctx context.Context, tenantID string, since time.Time) (map[SignalScope]SignalCounts, error) {
	rows, err := c.store.ListTenant(ctx, tenantID, Filter{Since: since})
	if err != nil {
		return nil, fmt.Errorf("count tenant signals: %w", err)
	}
	out := map[SignalScope]SignalCounts{}
	people := map[SignalScope]map[string]bool{}
	for _, f := range rows {
		if f.EventID == "" {
			continue
		}
		evt, ok, err := c.events.GetForRecipient(ctx, tenantID, f.UserID, f.EventID)
		if err != nil {
			return nil, fmt.Errorf("count tenant signals: %w", err)
		}
		if !ok || evt.AttentionClass == event.AttentionCritical {
			continue
		}
		key := NewSignalScope(evt.Source, evt.EventType)
		n := out[key]
		n.Signals++
		switch {
		case positiveSignal(f.Action):
			n.Positive++
		case negativeSignal(f.Action):
			n.Negative++
		case f.Action == SignalSnoozed:
			n.Snoozed++
		}
		if people[key] == nil {
			people[key] = map[string]bool{}
		}
		people[key][f.UserID] = true
		n.People = len(people[key])
		out[key] = n
	}
	return out, nil
}

// CountTenantSignals counts, per source and event type, the tenant's signals since the given
// time about its own non-critical events, in one grouped query. Signals with no event, or whose
// event is gone or critical, are left out.
func (p *PostgresStore) CountTenantSignals(ctx context.Context, tenantID string, since time.Time) (map[SignalScope]SignalCounts, error) {
	rows, err := p.db.QueryContext(ctx, `
		SELECT lower(e.source), lower(e.event_type),
			count(*) FILTER (WHERE f.action IN ('opened','acted')),
			count(*) FILTER (WHERE f.action IN ('dismissed','muted')),
			count(*) FILTER (WHERE f.action = 'snoozed'),
			count(*),
			count(DISTINCT f.user_id)
		FROM feedback f
		JOIN events e ON e.id = f.event_id AND e.tenant_id = f.tenant_id
		WHERE f.tenant_id = $1 AND f.created_at >= $2 AND f.event_id <> '' AND e.attention_class <> 'critical'
		GROUP BY 1, 2`, tenantID, since)
	if err != nil {
		return nil, fmt.Errorf("count tenant signals: %w", err)
	}
	defer rows.Close()
	out := map[SignalScope]SignalCounts{}
	for rows.Next() {
		var (
			key SignalScope
			n   SignalCounts
		)
		if err := rows.Scan(&key.Source, &key.EventType, &n.Positive, &n.Negative, &n.Snoozed, &n.Signals, &n.People); err != nil {
			return nil, fmt.Errorf("scan tenant signal counts: %w", err)
		}
		out[key] = n
	}
	return out, rows.Err()
}
