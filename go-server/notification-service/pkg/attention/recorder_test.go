package attention

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

type digestLog struct{ events []int }

func (l *digestLog) DigestStored(n int) { l.events = append(l.events, n) }

func TestGeneratorRecordsEveryStoredDigest(t *testing.T) {
	ctx := context.Background()
	g, _ := newGen([]event.Event{
		held("a", "star", t0.Add(time.Hour), event.DecisionDigest, nil),
		held("b", "push", t0.Add(2*time.Hour), event.DecisionDigest, nil),
	}, nil)
	log := &digestLog{}
	g.WithRecorder(log)
	for i := 0; i < 2; i++ { // the second finds nothing new and stores nothing
		if _, _, err := g.Generate(ctx, "test"); err != nil {
			t.Fatal(err)
		}
	}
	if _, made, err := g.GenerateFor(ctx, "test", "u1", nil); err != nil || !made {
		t.Fatalf("personal digest: %v %v", made, err)
	}
	if !slices.Equal(log.events, []int{2, 2}) {
		t.Fatalf("recorded = %v", log.events)
	}
}
