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

// ErrSuspectRules means a reload found a list without a locked rule that is in force, so it was ignored.
var ErrSuspectRules = errors.New("the stored rules lack a locked rule that is in force")

// reloadTimeout bounds one read of the store, so a hung read cannot hold up rule edits.
const reloadTimeout = 5 * time.Second

// WithLogger sets the logger KeepFresh reports to.
func (s *Service) WithLogger(l *slog.Logger) *Service {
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
	if !keepsLocked(s.applied, next) {
		return false, ErrSuspectRules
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

// keepsLocked reports whether every locked rule in force is still in next, locked and unchanged in effect.
func keepsLocked(inForce, next []policy.Rule) bool {
	for _, old := range inForce {
		if old.Locked && !slices.ContainsFunc(next, func(r policy.Rule) bool {
			return r.Locked && strings.EqualFold(r.Name, old.Name) && sameEffect(old, r)
		}) {
			return false
		}
	}
	return true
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
