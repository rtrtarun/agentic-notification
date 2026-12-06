package attention

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

// MaxTuningDelta bounds any score offset the heuristic will apply, whatever a
// store says. Configuration allows less; this is the last line of defence.
const MaxTuningDelta = 50

// DefaultTuningMaxAge is how long a snapshot may go without a refresh before the
// heuristic stops using it and scores events exactly as it does without tuning.
const DefaultTuningMaxAge = 5 * time.Minute

// Adjustment is one approved score offset, as the heuristic sees it.
type Adjustment struct {
	ID string
	// TenantID is the app workspace the adjustment belongs to. Empty (or the default tenant)
	// means the console workspace. A tenant adjustment applies only to that tenant's events,
	// and a workspace adjustment never applies to a tenant's.
	TenantID   string
	Source     string
	EventType  string
	Repository string // empty means every repository; tenant adjustments never use it
	Delta      int
	// Version is the set version when the adjustment last changed. Only a tenant adjustment
	// needs it: a tenant's tuned label carries the highest version among its adjustments.
	Version int
	// Summary is the plain-language evidence, shown in the event's reasons.
	Summary string
}

// Tuning is an in-memory snapshot of the approved adjustments. The live path
// only reads it: a lookup in a map, with no I/O. If the snapshot was never
// loaded, or has not been refreshed within its maximum age, it answers "no
// adjustment" and events are scored as they would be without learning.
//
// A nil *Tuning is valid and always answers "no adjustment".
type Tuning struct {
	mu      sync.RWMutex
	version int
	byScope map[string]Adjustment
	// tenantVersions is the version in the tuned label of each tenant's events.
	tenantVersions map[string]int
	loadedAt       time.Time
	maxAge         time.Duration
	now            func() time.Time
}

// NewTuning returns an empty snapshot. A non-positive maxAge uses DefaultTuningMaxAge.
func NewTuning(maxAge time.Duration) *Tuning {
	if maxAge <= 0 {
		maxAge = DefaultTuningMaxAge
	}
	return &Tuning{maxAge: maxAge, now: time.Now}
}

// WithClock replaces the clock; tests use it.
func (t *Tuning) WithClock(now func() time.Time) *Tuning {
	t.now = now
	return t
}

// Set replaces the snapshot with the active adjustments at the given set version.
// Offsets are clamped to ±MaxTuningDelta, for a tenant's adjustments as for the workspace's:
// the heuristic never answers critical, so no offset can make an event critical.
func (t *Tuning) Set(version int, adjustments []Adjustment) {
	if t == nil {
		return
	}
	m := make(map[string]Adjustment, len(adjustments))
	tenantVersions := map[string]int{}
	for _, a := range adjustments {
		switch {
		case a.Delta > MaxTuningDelta:
			a.Delta = MaxTuningDelta
		case a.Delta < -MaxTuningDelta:
			a.Delta = -MaxTuningDelta
		}
		if a.Delta == 0 {
			continue
		}
		if isWorkspace(a.TenantID) {
			a.TenantID = ""
			m[tuningKey(a.Source, a.EventType, a.Repository)] = a
			continue
		}
		a.Repository = ""
		m[tenantTuningKey(a.TenantID, a.Source, a.EventType)] = a
		if a.Version > tenantVersions[a.TenantID] {
			tenantVersions[a.TenantID] = a.Version
		}
	}
	t.mu.Lock()
	t.version, t.byScope, t.tenantVersions, t.loadedAt = version, m, tenantVersions, t.now()
	t.mu.Unlock()
}

// Version is the version of the set in force, or 0 when none is.
func (t *Tuning) Version() int {
	if t == nil {
		return 0
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.fresh() {
		return t.version
	}
	return 0
}

// Len is how many adjustments are in force.
func (t *Tuning) Len() int {
	if t == nil {
		return 0
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if !t.fresh() {
		return 0
	}
	return len(t.byScope)
}

// lookup returns the adjustment for an event, preferring one for its repository
// over one for the whole event type.
func (t *Tuning) lookup(evt event.Event) (Adjustment, int, bool) {
	if t == nil {
		return Adjustment{}, 0, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if !t.fresh() || len(t.byScope) == 0 {
		return Adjustment{}, 0, false
	}
	if !evt.IsDefaultTenant() {
		// A tenant event only ever meets its own tenant's adjustment, under its own key.
		a, ok := t.byScope[tenantTuningKey(evt.TenantID, evt.Source, evt.EventType)]
		return a, t.tenantVersions[evt.TenantID], ok
	}
	if evt.Repository != "" {
		if a, ok := t.byScope[tuningKey(evt.Source, evt.EventType, evt.Repository)]; ok {
			return a, t.version, true
		}
	}
	a, ok := t.byScope[tuningKey(evt.Source, evt.EventType, "")]
	return a, t.version, ok
}

// fresh reports whether the snapshot was loaded recently enough to use. Callers hold the lock.
func (t *Tuning) fresh() bool {
	return !t.loadedAt.IsZero() && t.now().Sub(t.loadedAt) <= t.maxAge
}

// isWorkspace says an adjustment's tenant id means the console workspace.
func isWorkspace(tenantID string) bool { return tenantID == "" || tenantID == event.DefaultTenant }

// tenantKeyPrefix starts the key of every tenant adjustment. A workspace key starts with a
// source, which never contains the record separator, so the two kinds of key cannot meet.
const tenantKeyPrefix = "t\x1e"

// tenantTuningKey is the key of a tenant's adjustment for a source and event type. The tenant
// id is compared as sent, with case.
func tenantTuningKey(tenantID, source, eventType string) string {
	return tenantKeyPrefix + tenantID + "\x1e" + tuningKey(source, eventType, "")
}

func tuningKey(source, eventType, repository string) string {
	return strings.ToLower(source) + "\x1f" + strings.ToLower(eventType) + "\x1f" + strings.ToLower(repository)
}

// TunedModel names the heuristic as tuned by the approved set with this version.
func TunedModel(version int) string { return fmt.Sprintf("%s+tuned-%d", ModelHeuristic, version) }
