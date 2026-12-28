package overrides

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// reloadTimeout bounds one read of the store, so a hung read cannot hold up writes.
const reloadTimeout = 5 * time.Second

// WithLogger sets the logger KeepFresh reports to.
func (s *Service) WithLogger(l *slog.Logger) *Service {
	s.logger = l
	return s
}

// Refresh reads the stored overrides and swaps the cache when their content changed.
// On an error the cached overrides stay.
func (s *Service) Refresh(ctx context.Context) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, reloadTimeout)
	defer cancel()
	next, err := s.store.Load(ctx)
	if err != nil {
		return false, fmt.Errorf("reload overrides: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if contentHash(next) == contentHash(s.list) {
		return false, nil
	}
	s.list = next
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
				s.logger.Warn("reloading the overrides failed; keeping the last good set", "error", err)
			case changed:
				s.logger.Info("overrides reloaded")
			}
		}
	}
}

// contentHash identifies a set of overrides; the order they arrive in does not matter.
func contentHash(list []Override) [sha256.Size]byte {
	sorted := slices.Clone(list)
	slices.SortFunc(sorted, func(a, b Override) int { return strings.Compare(a.ID, b.ID) })
	body, err := json.Marshal(sorted)
	if err != nil {
		return [sha256.Size]byte{}
	}
	return sha256.Sum256(body)
}
