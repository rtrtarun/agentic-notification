package server

import (
	"context"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/schedule"
)

const (
	retentionInterval = time.Hour
	// retentionLease is longer than the time for a purge. It applies only if a replica stops during a purge.
	retentionLease = 30 * time.Minute
)

// runRetention deletes events older than the retention period until ctx is
// cancelled. It reads the lease at start and then at short intervals. One replica purges in each hour.
func (s *Server) runRetention(ctx context.Context, purger event.Purger) {
	purge := func() {
		release, taken, err := schedule.Take(ctx, s.leases, schedule.Retention, retentionLease, retentionInterval)
		if err != nil {
			s.logFor(ctx).Error("event retention purge skipped", "error", err)
			return
		}
		if !taken {
			return
		}
		defer func() {
			if err := release(); err != nil {
				s.logFor(ctx).Warn("releasing the retention lease failed; it ends by itself", "error", err)
			}
		}()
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
	ticker := time.NewTicker(schedule.PollEvery(retentionInterval))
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
