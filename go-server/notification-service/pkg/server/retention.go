package server

import (
	"context"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

const retentionInterval = time.Hour

// runRetention deletes old events and old account link tokens until ctx is cancelled.
// It runs one time at start-up and then each hour. An event is old after the retention period.
// A retention period of zero keeps all events. The function still deletes old tokens.
func (s *Server) runRetention(ctx context.Context, purger event.Purger) {
	purge := func() {
		if s.auth != nil {
			if err := s.auth.PurgeTokens(ctx); err != nil {
				s.logFor(ctx).Error("account token purge failed", "error", err)
			}
		}
		if purger == nil || s.cfg.EventRetention <= 0 {
			return
		}
		cutoff := time.Now().Add(-s.cfg.EventRetention)
		deleted, err := purger.DeleteOlderThan(ctx, cutoff)
		switch {
		case err != nil:
			s.logFor(ctx).Error("event retention purge failed", "error", err)
		case deleted > 0:
			s.logFor(ctx).Info("purged expired events", "deleted", deleted, "retention", s.cfg.EventRetention.String())
		}
	}

	purge()
	ticker := time.NewTicker(retentionInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			purge()
		case <-ctx.Done():
			return
		}
	}
}
