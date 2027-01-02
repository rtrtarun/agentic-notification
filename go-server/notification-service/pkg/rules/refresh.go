package rules

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/agentpulse/notification-service/pkg/policy"
)

// ErrSuspectRules means a stored rule list drops or weakens a locked rule in force, so the service
// refused it: a reload keeps the rules in force, and a save writes nothing.
var ErrSuspectRules = errors.New("the stored rules drop or weaken a locked rule that is in force; repair the stored rules")

// reloadTimeout bounds one read of the store, so a hung read cannot hold up rule edits.
const reloadTimeout = 5 * time.Second

// WithLogger sets the logger that KeepFresh and the guard report to.
func (s *Service) WithLogger(l *slog.Logger) *Service {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logger = l
	return s
}

// Refresh reads the stored rules and hands them to the engine when their content changed,
// so a change made by another process applies here. On any error the rules in force stay.
// A list that drops or alters a locked rule in force is refused with ErrSuspectRules.
func (s *Service) Refresh(ctx context.Context) (bool, error) {
	// The lock is held across the read: an older list must never overwrite a newer local edit.
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, reloadTimeout)
	defer cancel()
	stored, err := s.store.List(ctx)
	if err != nil {
		return false, fmt.Errorf("reload rules: %w", err)
	}
	next := lockedFirst(stored)
	if err := s.guard(stored, next); err != nil {
		return false, err
	}
	if contentHash(next) == contentHash(s.applied) {
		return false, nil
	}
	s.apply(next)
	return true, nil
}

// KeepFresh runs Refresh every interval until ctx is cancelled. With a zero interval it does nothing.
func (s *Service) KeepFresh(ctx context.Context, every time.Duration) {
	if every <= 0 {
		return
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			changed, err := s.Refresh(ctx)
			switch {
			case errors.Is(err, ErrSuspectRules):
				// The guard already warned, one time for each different stored list.
			case err != nil && ctx.Err() == nil:
				s.logger.Warn("reloading the rules failed; keeping the rules in force", "error", err)
			case changed:
				s.logger.Info("rules reloaded")
			}
		}
	}
}

// apply hands the list to the engine and remembers it. The caller holds mu.
func (s *Service) apply(list []policy.Rule) {
	s.applied = slices.Clone(list)
	s.applier.SetRules(list)
}

// guard checks next against the locked rules in force. stored is the list as the store returned it.
// On a refusal it sets the refused state and warns one time for each different stored list.
// On a pass it clears the state and logs one information line if the state was set. The caller holds mu.
func (s *Service) guard(stored, next []policy.Rule) error {
	if missing := firstSuspectLocked(s.applied, next); missing != "" {
		s.refused.Store(true)
		if hash := contentHash(stored); hash != s.refusedList {
			s.refusedList = hash
			s.logger.Warn("the stored rules are refused; keeping the rules in force", "rule", missing)
		}
		return ErrSuspectRules
	}
	if s.refused.Swap(false) {
		s.logger.Info("the stored rules are accepted again")
	}
	s.refusedList = [sha256.Size]byte{}
	return nil
}

// Refused reports whether the last guard check refused the stored rules. It reads an atomic only,
// so a metrics scrape never waits for a store read that holds mu.
func (s *Service) Refused() bool { return s.refused.Load() }

// keepsLocked reports whether every locked rule in force is still in next, locked and unchanged in effect.
func keepsLocked(inForce, next []policy.Rule) bool {
	return firstSuspectLocked(inForce, next) == ""
}

// firstSuspectLocked names the first locked rule in force that next drops, unlocks, changes in
// effect or puts in another relative order, or returns "". The first match decides the class of
// an event, so a swap of two locked rules can demote a critical event.
func firstSuspectLocked(inForce, next []policy.Rule) string {
	if name := firstMissingLocked(inForce, next); name != "" {
		return name
	}
	if name := firstDuplicateName(next); name != "" {
		return name
	}
	return firstMisorderedLocked(inForce, next)
}

// firstDuplicateName names the first rule in list whose name an earlier rule has, ignoring case,
// or returns "". A second rule with the name of a locked rule could hide it.
func firstDuplicateName(list []policy.Rule) string {
	seen := make(map[string]bool, len(list))
	for _, r := range list {
		key := strings.ToLower(r.Name)
		if seen[key] {
			return r.Name
		}
		seen[key] = true
	}
	return ""
}

// firstMisorderedLocked names the first locked rule in force that next puts before a locked rule
// that was before it in force, or a new locked rule that next puts before a locked rule in force,
// or returns "". Call it when no locked rule is missing.
func firstMisorderedLocked(inForce, next []policy.Rule) string {
	inForceNames := make(map[string]bool, len(inForce))
	for _, r := range inForce {
		if r.Locked {
			inForceNames[strings.ToLower(r.Name)] = true
		}
	}
	newLocked := ""
	for _, r := range next {
		switch {
		case !r.Locked:
		case !inForceNames[strings.ToLower(r.Name)]:
			if newLocked == "" {
				newLocked = r.Name
			}
		case newLocked != "":
			// A new locked rule above a locked rule in force could match first and demote a critical event.
			return newLocked
		}
	}
	var want []string
	for _, r := range inForce {
		if r.Locked {
			want = append(want, strings.ToLower(r.Name))
		}
	}
	var got []string
	for _, r := range next {
		if r.Locked && slices.Contains(want, strings.ToLower(r.Name)) {
			got = append(got, strings.ToLower(r.Name))
		}
	}
	for i := range want {
		if i >= len(got) || want[i] != got[i] {
			return inForce[indexOfName(inForce, want[i])].Name
		}
	}
	return ""
}

// indexOfName returns the index of the first rule with this lower-case name, or 0.
func indexOfName(list []policy.Rule, lower string) int {
	for i, r := range list {
		if strings.ToLower(r.Name) == lower {
			return i
		}
	}
	return 0
}

// firstMissingLocked names the first locked rule in force that next drops, unlocks or changes in
// effect, or returns "".
func firstMissingLocked(inForce, next []policy.Rule) string {
	for _, old := range inForce {
		if old.Locked && !slices.ContainsFunc(next, func(r policy.Rule) bool {
			return r.Locked && strings.EqualFold(r.Name, old.Name) && sameEffect(old, r)
		}) {
			return old.Name
		}
	}
	return ""
}

// sameEffect compares what two rules match and decide. JSON is compared because a number from the
// rules file and the same number read from the store have different Go types.
func sameEffect(a, b policy.Rule) bool {
	effect := func(r policy.Rule) []byte {
		out, err := json.Marshal([]any{r.When, r.Then, r.Disabled})
		if err != nil {
			return nil
		}
		return out
	}
	want := effect(a)
	return want != nil && bytes.Equal(want, effect(b))
}

// contentHash identifies a rule list, order included. A list that cannot be encoded hashes to zero.
func contentHash(list []policy.Rule) [sha256.Size]byte {
	body, err := json.Marshal(list)
	if err != nil {
		return [sha256.Size]byte{}
	}
	return sha256.Sum256(body)
}
