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

// runRetention deletes old events and old account link tokens until ctx is cancelled.
// Each replica deletes old tokens at start-up and then each hour. Only one replica purges events in
// each hour: it reads the event lease at start-up and then at short intervals.
// A retention period of zero keeps all events. The function still deletes old tokens.
func (s *Server) runRetention(ctx context.Context, purger event.Purger) {
	purgeTokens := func() {
		if s.auth == nil {
			return
		}
		if err := s.auth.PurgeTokens(ctx); err != nil {
			s.logFor(ctx).Error("account token purge failed", "error", err)
		}
	}
	purgeEvents := func() {
		if purger == nil || s.cfg.EventRetention <= 0 {
			return
		}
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

	purgeTokens()
	purgeEvents()
	tokenTicker := time.NewTicker(retentionInterval)
	defer tokenTicker.Stop()
	eventTicker := time.NewTicker(schedule.PollEvery(retentionInterval))
	defer eventTicker.Stop()
	for {
		select {
		case <-tokenTicker.C:
			purgeTokens()
		case <-eventTicker.C:
			purgeEvents()
		case <-ctx.Done():
			return
		}
	}
}
