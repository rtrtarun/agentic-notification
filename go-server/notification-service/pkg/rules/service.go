// Package rules lets people manage the Layer 1 policy rules while the service
// runs: list, create, edit, disable, delete, reorder and dry-run them. It owns
// persistence and validation; evaluation stays in package policy, and AI is not
// involved anywhere here.
//
// Locked rules protect critical routing. They cannot be edited, disabled or
// removed, and they always run before unlocked rules, so a broad rule added
// later can never capture a security event ahead of them.
package rules

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
)

// Errors the HTTP layer maps to status codes.
var (
	ErrNotFound = errors.New("rule not found")
	ErrLocked   = errors.New("this rule is locked: it protects critical routing")
	ErrInvalid  = errors.New("invalid rule")
)

// Limits on what a rule may contain.
const (
	MaxRules       = 100
	maxName        = 80
	maxDescription = 300
	maxReason      = 200
	maxPattern     = 100
)

// Store keeps the ordered rule list.
type Store interface {
	List(ctx context.Context) ([]policy.Rule, error)
	// Replace stores exactly this list, in this order.
	Replace(ctx context.Context, rules []policy.Rule) error
}

// Applier receives the rule list after every change. *policy.Engine satisfies it.
type Applier interface {
	SetRules(rules []policy.Rule)
}

// Service manages the rule list.
type Service struct {
	store   Store
	applier Applier
	newID   func() string
	mu      sync.Mutex    // serialises read-modify-write cycles and reloads
	applied []policy.Rule // the list the applier holds; guarded by mu
	logger  *slog.Logger
	// refused is true while the last guard check refused the stored rules.
	refused atomic.Bool
	// refusedList is the hash of the last refused stored list; guarded by mu.
	refusedList [sha256.Size]byte
}

// NewService loads the stored rules, seeds them from seed when the store is empty, and hands the
// result to the engine. For each locked seed rule, the seed wins: a missing rule is added, and a
// stored rule of the same name that is unlocked or changed in effect is replaced. The locked rules
// follow the order of the seed.
func NewService(ctx context.Context, store Store, applier Applier, seed []policy.Rule) (*Service, error) {
	s := &Service{store: store, applier: applier, newID: randomID, logger: slog.Default()}
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, err := store.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("load rules: %w", err)
	}
	if name := firstLockedBeforeCritical(seed); name != "" {
		s.logger.Warn("the rules file puts a locked rule that is not critical before a locked critical rule", "rule", name)
	}
	merged, repaired := mergeSeed(stored, seed, s.newID)
	for _, name := range repaired {
		s.logger.Warn("a stored locked rule differs from the rules file; the rules file wins", "rule", name)
	}
	if len(repaired) > 0 || len(merged) != len(stored) || !sameOrder(merged, stored) {
		if err := store.Replace(ctx, merged); err != nil {
			return nil, fmt.Errorf("seed rules: %w", err)
		}
	}
	s.apply(merged)
	return s, nil
}

// firstLockedBeforeCritical names the first locked rule in seed that is not critical and comes before
// a locked critical rule, or returns "". Such a rule can match first and demote a critical event.
func firstLockedBeforeCritical(seed []policy.Rule) string {
	name := ""
	for _, r := range seed {
		switch {
		case !r.Locked:
		case r.Then.AttentionClass == event.AttentionCritical:
			if name != "" {
				return name
			}
		case name == "":
			name = r.Name
		}
	}
	return ""
}

// WithIDGenerator replaces the ID source; for tests.
func (s *Service) WithIDGenerator(f func() string) *Service {
	s.newID = f
	return s
}

func randomID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic("rules: no randomness available: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// mergeSeed returns the stored rules, or the seed when nothing is stored, with IDs assigned and
// locked rules first. A locked seed rule that is missing is added. A stored rule of the same name
// that is not locked, or that differs in effect, is replaced by the seed rule and keeps its ID.
// The locked rules that the seed names follow the seed order; other locked rules come after them.
// A second stored rule with the name of a locked seed rule is dropped. repaired holds the names of the changed rules.
func mergeSeed(stored, seed []policy.Rule, newID func() string) (list []policy.Rule, repaired []string) {
	list = stored
	if len(list) == 0 {
		list = append([]policy.Rule(nil), seed...)
	} else {
		list = append([]policy.Rule(nil), stored...)
		have := map[string]bool{}
		kept := list[:0:0]
		for i, r := range list {
			key := strings.ToLower(r.Name)
			if have[key] {
				// A second rule with the name of a locked seed rule could demote a critical event.
				if _, ok := lockedSeed(seed, r.Name); ok {
					repaired = append(repaired, r.Name)
					continue
				}
				kept = append(kept, r)
				continue
			}
			have[key] = true
			want, ok := lockedSeed(seed, r.Name)
			if ok && !(r.Locked && sameEffect(want, r)) {
				want.ID = r.ID
				list[i] = want
				repaired = append(repaired, want.Name)
			}
			kept = append(kept, list[i])
		}
		list = kept
		for _, r := range seed {
			if r.Locked && !have[strings.ToLower(r.Name)] {
				have[strings.ToLower(r.Name)] = true
				list = append(list, r)
			}
		}
	}
	used := map[string]bool{}
	for i := range list {
		if list[i].ID == "" || used[list[i].ID] {
			list[i].ID = newID()
		}
		used[list[i].ID] = true
	}
	return seedOrder(lockedFirst(list), seed), repaired
}

// lockedSeed returns the locked seed rule with this name, ignoring case.
func lockedSeed(seed []policy.Rule, name string) (policy.Rule, bool) {
	for _, r := range seed {
		if r.Locked && strings.EqualFold(r.Name, name) {
			return r, true
		}
	}
	return policy.Rule{}, false
}

// seedOrder sorts the locked rules at the start of list by the position of their name among the
// locked seed rules. Locked rules that the seed does not name keep their order after the others.
func seedOrder(list, seed []policy.Rule) []policy.Rule {
	pos := func(r policy.Rule) int {
		n := 0
		for _, s := range seed {
			if !s.Locked {
				continue
			}
			if strings.EqualFold(s.Name, r.Name) {
				return n
			}
			n++
		}
		return n
	}
	locked := 0
	for locked < len(list) && list[locked].Locked {
		locked++
	}
	sort.SliceStable(list[:locked], func(i, j int) bool { return pos(list[i]) < pos(list[j]) })
	return list
}

// lockedFirst keeps relative order within each group.
func lockedFirst(list []policy.Rule) []policy.Rule {
	out := make([]policy.Rule, 0, len(list))
	for _, r := range list {
		if r.Locked {
			out = append(out, r)
		}
	}
	for _, r := range list {
		if !r.Locked {
			out = append(out, r)
		}
	}
	return out
}

func sameOrder(a, b []policy.Rule) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID {
			return false
		}
	}
	return true
}

// List returns the rules in evaluation order.
func (s *Service) List(ctx context.Context) ([]policy.Rule, error) {
	return s.store.List(ctx)
}

// Create appends an unlocked rule after the existing ones.
func (s *Service) Create(ctx context.Context, in policy.Rule) (policy.Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.store.List(ctx)
	if err != nil {
		return policy.Rule{}, err
	}
	if len(list) >= MaxRules {
		return policy.Rule{}, fmt.Errorf("%w: at most %d rules", ErrInvalid, MaxRules)
	}
	rule, err := normalise(in, list, "")
	if err != nil {
		return policy.Rule{}, err
	}
	rule.ID = s.newID()
	if err := s.save(ctx, list, append(slices.Clone(list), rule)); err != nil {
		return policy.Rule{}, err
	}
	return rule, nil
}

// Update replaces an unlocked rule's content. The ID and position stay.
func (s *Service) Update(ctx context.Context, id string, in policy.Rule) (policy.Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.store.List(ctx)
	if err != nil {
		return policy.Rule{}, err
	}
	idx := indexOf(list, id)
	if idx < 0 {
		return policy.Rule{}, ErrNotFound
	}
	if list[idx].Locked {
		return policy.Rule{}, ErrLocked
	}
	rule, err := normalise(in, list, id)
	if err != nil {
		return policy.Rule{}, err
	}
	rule.ID = id
	next := slices.Clone(list)
	next[idx] = rule
	if err := s.save(ctx, list, next); err != nil {
		return policy.Rule{}, err
	}
	return rule, nil
}

// Delete removes an unlocked rule.
func (s *Service) Delete(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.store.List(ctx)
	if err != nil {
		return err
	}
	idx := indexOf(list, id)
	if idx < 0 {
		return ErrNotFound
	}
	if list[idx].Locked {
		return ErrLocked
	}
	return s.save(ctx, list, slices.Delete(slices.Clone(list), idx, idx+1))
}

// Reorder sets the evaluation order. ids must name every rule exactly once and
// every locked rule must come before every unlocked one, in the order the locked rules have now.
func (s *Service) Reorder(ctx context.Context, ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.store.List(ctx)
	if err != nil {
		return err
	}
	if len(ids) != len(list) {
		return fmt.Errorf("%w: send every rule id exactly once", ErrInvalid)
	}
	byID := make(map[string]policy.Rule, len(list))
	for _, r := range list {
		byID[r.ID] = r
	}
	out := make([]policy.Rule, 0, len(list))
	seenUnlocked := false
	var lockedNow, lockedAsked []string
	for _, r := range list {
		if r.Locked {
			lockedNow = append(lockedNow, r.ID)
		}
	}
	for _, id := range ids {
		r, ok := byID[id]
		if !ok {
			return fmt.Errorf("%w: unknown or repeated rule id", ErrInvalid)
		}
		delete(byID, id)
		if r.Locked && seenUnlocked {
			return fmt.Errorf("%w: locked rules must stay above all other rules", ErrInvalid)
		}
		seenUnlocked = seenUnlocked || !r.Locked
		if r.Locked {
			lockedAsked = append(lockedAsked, r.ID)
		}
		out = append(out, r)
	}
	// The first matching rule decides the class of an event, so a swap of locked rules is refused.
	if !slices.Equal(lockedNow, lockedAsked) {
		return fmt.Errorf("%w: locked rules must keep their order", ErrInvalid)
	}
	return s.save(ctx, list, out)
}

// save checks next against the locked rules in force, then stores and applies lockedFirst(next).
// stored is the list read at the start of the change. A refusal writes nothing. The caller holds mu.
func (s *Service) save(ctx context.Context, stored, next []policy.Rule) error {
	if err := s.guard(stored, next); err != nil {
		return err
	}
	next = lockedFirst(next)
	if err := s.store.Replace(ctx, next); err != nil {
		return err
	}
	s.apply(next)
	return nil
}

func indexOf(list []policy.Rule, id string) int {
	for i, r := range list {
		if r.ID == id {
			return i
		}
	}
	return -1
}

// emptiedByStrip names the first condition that has text now and would have none without U+0000,
// or returns "". The name is safe to show; the value is never repeated.
func emptiedByStrip(c policy.RuleCondition) string {
	for _, f := range []struct{ name, value string }{
		{"when.source", c.Source}, {"when.eventType", c.EventType}, {"when.repository", c.Repository},
	} {
		if strings.TrimSpace(f.value) != "" && strings.TrimSpace(event.StripNULString(f.value)) == "" {
			return f.name
		}
	}
	return ""
}

// stripRule returns the rule without U+0000 in any of its text, leaving the caller's slices alone.
// The id is not text a rule carries: it is assigned by the service.
func stripRule(r policy.Rule) policy.Rule {
	r.Name = event.StripNULString(r.Name)
	r.Description = event.StripNULString(r.Description)
	r.When.Source = event.StripNULString(r.When.Source)
	r.When.EventType = event.StripNULString(r.When.EventType)
	r.When.Repository = event.StripNULString(r.When.Repository)
	r.When.PayloadMatch = slices.Clone(r.When.PayloadMatch)
	for i := range r.When.PayloadMatch {
		p := &r.When.PayloadMatch[i]
		p.Field, p.Op = event.StripNULString(p.Field), event.StripNULString(p.Op)
		if v, ok := p.Value.(string); ok {
			p.Value = event.StripNULString(v)
		}
	}
	r.Then.AttentionClass = event.StripNULString(r.Then.AttentionClass)
	r.Then.Reason = event.StripNULString(r.Then.Reason)
	r.Then.Channels = event.StripNULStrings(r.Then.Channels)
	return r
}

// normalise validates a rule from the API. ownID is the ID being edited, so a
// rule may keep its own name.
func normalise(in policy.Rule, existing []policy.Rule, ownID string) (policy.Rule, error) {
	r := in
	r.Locked = false // only seeds and the rules file can lock a rule
	// An empty condition matches everything, so the strip must not be what empties one.
	if field := emptiedByStrip(r.When); field != "" {
		return r, fmt.Errorf("%w: %s must contain text other than U+0000", ErrInvalid, field)
	}
	r = stripRule(r) // U+0000 cannot be stored
	r.Name = strings.TrimSpace(r.Name)
	r.Description = strings.TrimSpace(r.Description)
	r.Then.Reason = strings.TrimSpace(r.Then.Reason)
	r.When.Source = strings.TrimSpace(r.When.Source)
	r.When.EventType = strings.TrimSpace(r.When.EventType)
	r.When.Repository = strings.TrimSpace(r.When.Repository)

	if r.Name == "" || utf8.RuneCountInString(r.Name) > maxName {
		return r, fmt.Errorf("%w: name is required and at most %d characters", ErrInvalid, maxName)
	}
	for _, other := range existing {
		if other.ID != ownID && strings.EqualFold(other.Name, r.Name) {
			return r, fmt.Errorf("%w: a rule named %q already exists", ErrInvalid, r.Name)
		}
	}
	if utf8.RuneCountInString(r.Description) > maxDescription {
		return r, fmt.Errorf("%w: description is at most %d characters", ErrInvalid, maxDescription)
	}
	switch r.Then.AttentionClass {
	case event.AttentionCritical, event.AttentionStandard, event.AttentionBackground:
	default:
		return r, fmt.Errorf("%w: attentionClass must be critical, standard or background", ErrInvalid)
	}
	if r.Then.Adaptive && r.Then.AttentionClass == event.AttentionCritical {
		return r, fmt.Errorf("%w: a critical rule cannot be adaptive; critical events never reach Attention Intelligence", ErrInvalid)
	}
	// Copy before tidying so the caller's slices are never edited in place.
	r.When.PayloadMatch = append([]policy.Predicate(nil), r.When.PayloadMatch...)
	for i := range r.When.PayloadMatch {
		r.When.PayloadMatch[i].Field = strings.TrimSpace(r.When.PayloadMatch[i].Field)
		r.When.PayloadMatch[i].Op = strings.ToLower(strings.TrimSpace(r.When.PayloadMatch[i].Op))
	}
	if err := policy.ValidatePredicates(r.When.PayloadMatch); err != nil {
		return r, fmt.Errorf("%w: %s", ErrInvalid, err.Error())
	}
	r.Then.Channels = append([]string(nil), r.Then.Channels...)
	for i := range r.Then.Channels {
		r.Then.Channels[i] = strings.ToLower(strings.TrimSpace(r.Then.Channels[i]))
	}
	if err := policy.ValidateChannels(r.Then.AttentionClass, r.Then.Channels); err != nil {
		return r, fmt.Errorf("%w: %s", ErrInvalid, err.Error())
	}
	if r.Then.Reason == "" {
		r.Then.Reason = "matched rule " + r.Name
	}
	if utf8.RuneCountInString(r.Then.Reason) > maxReason {
		return r, fmt.Errorf("%w: reason is at most %d characters", ErrInvalid, maxReason)
	}
	for field, pattern := range map[string]string{"source": r.When.Source, "eventType": r.When.EventType, "repository": r.When.Repository} {
		if utf8.RuneCountInString(pattern) > maxPattern {
			return r, fmt.Errorf("%w: %s is at most %d characters", ErrInvalid, field, maxPattern)
		}
		if err := policy.ValidatePattern(pattern); err != nil {
			return r, fmt.Errorf("%w: %s is not a valid pattern", ErrInvalid, field)
		}
	}
	return r, nil
}

// Sample is an event described by the three fields rules look at.
type Sample struct {
	Source     string `json:"source"`
	EventType  string `json:"eventType"`
	Repository string `json:"repository"`
	// Payload is optional sample content for rules that match on payload predicates.
	Payload map[string]any `json:"payload,omitempty"`
}

// Step is one rule's part in a dry run.
type Step struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Disabled bool   `json:"disabled,omitempty"`
	Matched  bool   `json:"matched"`
	// Winner is the rule that decided the outcome: the first enabled match.
	Winner bool `json:"winner,omitempty"`
}

// Result is what a dry run decided.
type Result struct {
	Matched        bool   `json:"matched"`
	AttentionClass string `json:"attentionClass"`
	Reason         string `json:"reason"`
	MatchedRule    string `json:"matchedRule,omitempty"`
	// Channels is the matched rule's channel override, if it has one.
	Channels []string `json:"channels,omitempty"`
	// Bypassed is true for critical outcomes: they never reach the AI layer.
	Bypassed bool   `json:"aiBypassed"`
	Steps    []Step `json:"steps"`
}

// Test dry-runs the sample through the current rules. Nothing is stored or delivered.
func (s *Service) Test(ctx context.Context, in Sample) (Result, error) {
	list, err := s.store.List(ctx)
	if err != nil {
		return Result{}, err
	}
	// The sample is cleaned as a real event is, so the dry run shows what would happen.
	in.Source, in.EventType = event.StripNULString(in.Source), event.StripNULString(in.EventType)
	in.Repository, in.Payload = event.StripNULString(in.Repository), event.StripNULMap(in.Payload)
	return Evaluate(list, in), nil
}

// Evaluate is the pure dry run behind Test. An unmatched event falls back to
// standard, exactly as the pipeline does.
func Evaluate(list []policy.Rule, in Sample) Result {
	evt := event.Event{Source: in.Source, EventType: in.EventType, Repository: in.Repository, Payload: in.Payload}
	res := Result{AttentionClass: event.AttentionStandard, Reason: "no matching rule, default standard", Steps: make([]Step, 0, len(list))}
	for _, r := range list {
		step := Step{ID: r.ID, Name: r.Name, Disabled: r.Disabled}
		step.Matched = !r.Disabled && policy.Matches(r.When, evt)
		if step.Matched && !res.Matched {
			step.Winner = true
			res.Matched = true
			res.AttentionClass, res.Reason, res.MatchedRule = r.Then.AttentionClass, r.Then.Reason, r.Name
			if r.Then.AttentionClass != event.AttentionCritical {
				res.Channels = append([]string(nil), r.Then.Channels...)
			}
		}
		res.Steps = append(res.Steps, step)
	}
	res.Bypassed = res.AttentionClass == event.AttentionCritical
	return res
}
