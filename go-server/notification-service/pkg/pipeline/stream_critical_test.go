package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/agentpulse/notification-service/pkg/event"
	"github.com/agentpulse/notification-service/pkg/policy"
	"github.com/agentpulse/notification-service/pkg/stream"
)

type failingBus struct{}

func (failingBus) Publish(context.Context, stream.Envelope) error { return errors.New("down") }
func (failingBus) Subscribe(context.Context) (stream.Feed, error) {
	return nil, errors.New("down")
}

// stuckBus never returns from a publish, even when the context ends, until the test releases it.
type stuckBus struct {
	failingBus
	release chan struct{}
}

func (b stuckBus) Publish(context.Context, stream.Envelope) error {
	<-b.release
	return nil
}

// silentRedis accepts connections and never answers, like a Redis that hangs.
func silentRedis(t *testing.T) stream.Bus {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		var open []net.Conn
		defer func() {
			for _, c := range open {
				_ = c.Close()
			}
			close(closed)
		}()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			open = append(open, c)
		}
	}()
	client := redis.NewClient(&redis.Options{Addr: l.Addr().String(), ContextTimeoutEnabled: true, MaxRetries: -1})
	t.Cleanup(func() {
		_ = client.Close()
		_ = l.Close()
		<-closed
	})
	return stream.NewRedisBus(client, stream.ChannelDefault)
}

func TestCriticalEventsAreDeliveredAndStoredWhenTheLiveUpdateBusFails(t *testing.T) {
	const events = 300 // more than the outbox holds
	buses := map[string]func(t *testing.T) stream.Bus{
		"publish fails": func(*testing.T) stream.Bus { return failingBus{} },
		"publish never returns": func(t *testing.T) stream.Bus {
			b := stuckBus{release: make(chan struct{})}
			t.Cleanup(func() { close(b.release) })
			return b
		},
		"redis hangs": silentRedis,
	}
	for name, newBus := range buses {
		t.Run(name, func(t *testing.T) {
			broker := stream.NewBroker(1).WithBus(newBus(t), slog.New(slog.NewTextHandler(io.Discard, nil)))
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); broker.Run(ctx) }()
			t.Cleanup(func() { // runs before the bus cleanup releases a stuck publish
				cancel()
				if name != "publish never returns" {
					<-done
				}
			})
			p, repo, provider := newTestPipeline([]policy.Rule{criticalPRRule})
			p.WithPublisher(broker)

			started := time.Now()
			for i := 0; i < events; i++ {
				id := fmt.Sprintf("c%d", i)
				got, err := p.Handle(context.Background(), prEvent(id))
				if err != nil || got.DecisionState.Status != event.DecisionSent {
					t.Fatalf("handle %s: %v %+v", id, err, got.DecisionState)
				}
				if s := stored(t, repo, id).DecisionState.Status; s != event.DecisionSent {
					t.Fatalf("%s stored as %s", id, s)
				}
			}
			// A publish on the event path would hang, or cost its 2 s timeout for each event.
			if took := time.Since(started); took > 10*time.Second {
				t.Fatalf("%d critical events took %v", events, took)
			}
			if len(provider.sent) != events {
				t.Fatalf("sends = %d", len(provider.sent))
			}
		})
	}
}
