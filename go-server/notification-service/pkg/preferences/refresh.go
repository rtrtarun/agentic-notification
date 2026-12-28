package preferences

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"
)

// reloadTimeout bounds one read of the store, so a hung read cannot hold up updates.
const reloadTimeout = 5 * time.Second

// WithLogger sets the logger KeepFresh reports to.
func (s *Service) WithLogger(l *slog.Logger) *Service {
	s.logger = l
	return s
}

// Refresh reads the stored workspace preferences and swaps the cache when their content changed.
// On an error the cached preferences stay.
func (s *Service) Refresh(ctx context.Context) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, reloadTimeout)
	defer cancel()
	next, ok, err := s.store.Load(ctx)
	if err != nil {
		return false, fmt.Errorf("reload preferences: %w", err)
	}
	if !ok {
		next = Default()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if contentHash(next) == contentHash(s.cur) {
		return false, nil
	}
	s.cur = next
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
				s.logger.Warn("reloading the preferences failed; keeping the last good set", "error", err)
			case changed:
				s.logger.Info("preferences reloaded")
			}
		}
	}
}

func contentHash(p Preferences) [sha256.Size]byte {
	body, err := json.Marshal(p)
	if err != nil {
		return [sha256.Size]byte{}
	}
	return sha256.Sum256(body)
}
