package server

import (
	"context"
	"sync"
	"time"
)

// keepConfigFresh reloads the cached rules, overrides and workspace preferences until ctx is
// cancelled, so a change made through another replica applies here (milestone 48c).
func (s *Server) keepConfigFresh(ctx context.Context, background *sync.WaitGroup) {
	every := s.cfg.ConfigRefreshInterval
	if every <= 0 {
		return
	}
	for _, keep := range []func(context.Context, time.Duration){
		s.rules.WithLogger(s.logger).KeepFresh,
		s.overrides.WithLogger(s.logger).KeepFresh,
		s.preferences.WithLogger(s.logger).KeepFresh,
	} {
		background.Add(1)
		// keep is passed in: before Go 1.22 the loop variable is shared by every iteration.
		go func(keep func(context.Context, time.Duration)) {
			defer background.Done()
			keep(ctx, every)
		}(keep)
	}
}
