package learning

import (
	"context"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/schedule"
)

func TestReplicasShareOneScheduledLearningRun(t *testing.T) {
	ctx := context.Background()
	leases := schedule.NewMemoryStore()
	r := newTuneRig(TunerConfig{})
	for i := 0; i < 3; i++ { // three replicas on the same leases and runs
		r.tuner.scheduledRun(ctx, leases, time.Hour)
		time.Sleep(2 * time.Millisecond)
	}
	runs, err := r.tuner.Runs(ctx, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %d %v, want 1", len(runs), err)
	}
}
