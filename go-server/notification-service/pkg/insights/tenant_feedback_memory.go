package insights

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/feedback"
)

// payloadLabels is the payload key an app puts its labels under.
const payloadLabels = "labels"

// Event decisions that count as delivered, and the signals the report counts.
var (
	deliveredStatuses = map[string]bool{event.DecisionSent: true, event.DecisionQueued: true}
	countedSignals    = map[string]bool{
		feedback.SignalActed: true, feedback.SignalDismissed: true,
		feedback.SignalMuted: true, feedback.SignalSnoozed: true,
	}
)

// TenantEventReader lists one tenant's events. event.InMemoryRepository implements it.
type TenantEventReader interface {
	ListTenantSince(ctx context.Context, tenantID string, since time.Time) ([]event.Event, error)
}

// MemoryTenantFeedbackStore is the in-process TenantFeedbackStore, used without a database and in
// tests. It loops over the tenant's events and feedback, with the same definitions as the
// PostgreSQL statement.
type MemoryTenantFeedbackStore struct {
	events   TenantEventReader
	feedback feedback.TenantStore
}

// NewMemoryTenantFeedbackStore builds the store over the event and feedback stores.
func NewMemoryTenantFeedbackStore(events TenantEventReader, fb feedback.TenantStore) *MemoryTenantFeedbackStore {
	return &MemoryTenantFeedbackStore{events: events, feedback: fb}
}

type groupKey struct {
	eventType string
	hasLabel  bool
	label     string
}

type groupAcc struct {
	FeedbackGroup
	delivered, acted, dismissed, muted, snoozed map[string]bool
	users                                       map[string]bool
}

// FeedbackGroups implements TenantFeedbackStore.
func (m *MemoryTenantFeedbackStore) FeedbackGroups(ctx context.Context, tenantID string, since time.Time, limit int) ([]FeedbackGroup, error) {
	events, err := m.events.ListTenantSince(ctx, tenantID, since)
	if err != nil {
		return nil, fmt.Errorf("list tenant events: %w", err)
	}
	rows, err := m.feedback.ListTenant(ctx, tenantID, feedback.Filter{})
	if err != nil {
		return nil, fmt.Errorf("list tenant feedback: %w", err)
	}
	signals := map[string]map[string]bool{} // event id -> counted signals
	for _, f := range rows {
		if f.EventID == "" || !countedSignals[f.Action] {
			continue
		}
		if signals[f.EventID] == nil {
			signals[f.EventID] = map[string]bool{}
		}
		signals[f.EventID][f.Action] = true
	}

	accs := map[groupKey]*groupAcc{}
	for _, e := range events {
		for _, key := range keysOf(e) {
			acc := accs[key]
			if acc == nil {
				acc = &groupAcc{
					delivered: map[string]bool{}, acted: map[string]bool{}, dismissed: map[string]bool{},
					muted: map[string]bool{}, snoozed: map[string]bool{}, users: map[string]bool{},
				}
				accs[key] = acc
			}
			if e.DecisionState != nil && deliveredStatuses[e.DecisionState.Status] {
				acc.delivered[e.ID] = true
			}
			for signal, set := range map[string]map[string]bool{
				feedback.SignalActed: acc.acted, feedback.SignalDismissed: acc.dismissed,
				feedback.SignalMuted: acc.muted, feedback.SignalSnoozed: acc.snoozed,
			} {
				if signals[e.ID][signal] {
					set[e.ID] = true
				}
			}
			if e.RecipientID != "" {
				acc.users[e.RecipientID] = true
			}
		}
	}

	keys := make([]groupKey, 0, len(accs))
	for k := range accs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		switch {
		case a.eventType != b.eventType:
			return a.eventType < b.eventType
		case a.hasLabel != b.hasLabel:
			return !a.hasLabel // the null label first
		default:
			return a.label < b.label
		}
	})
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	out := make([]FeedbackGroup, 0, len(keys))
	for _, k := range keys {
		acc := accs[k]
		g := FeedbackGroup{
			EventType: k.eventType, Delivered: int64(len(acc.delivered)), Acted: int64(len(acc.acted)),
			Dismissed: int64(len(acc.dismissed)), Muted: int64(len(acc.muted)), Snoozed: int64(len(acc.snoozed)),
			Users: int64(len(acc.users)),
		}
		if k.hasLabel {
			label := k.label
			g.Label = &label
		}
		out = append(out, g)
	}
	return out, nil
}

// keysOf is the rows an event counts in: one per distinct string label, or the null label when it
// has none. A labels value that is not a list, and list items that are not strings, are ignored.
func keysOf(e event.Event) []groupKey {
	seen := map[string]bool{}
	var keys []groupKey
	add := func(v any) {
		if s, ok := v.(string); ok && !seen[s] {
			seen[s] = true
			keys = append(keys, groupKey{eventType: e.EventType, hasLabel: true, label: s})
		}
	}
	switch list := e.Payload[payloadLabels].(type) {
	case []any:
		for _, v := range list {
			add(v)
		}
	case []string:
		for _, v := range list {
			add(v)
		}
	}
	if len(keys) == 0 {
		keys = append(keys, groupKey{eventType: e.EventType})
	}
	return keys
}
