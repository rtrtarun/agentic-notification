package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// confirmTimeout bounds the wait for Redis to confirm a subscription.
	confirmTimeout = 5 * time.Second
	// healthInterval is how long a feed stays silent before it pings Redis. A second silent
	// interval ends the feed, so a dead connection is found and replaced.
	healthInterval = 10 * time.Second
)

// RedisBus is a Bus over one Redis pub/sub channel.
type RedisBus struct {
	client  *redis.Client
	channel string
	health  time.Duration
}

// NewRedisBus publishes to and subscribes to channel. Set ContextTimeoutEnabled on the client,
// so that the context of a publish bounds it when Redis stops answering.
func NewRedisBus(client *redis.Client, channel string) *RedisBus {
	return &RedisBus{client: client, channel: channel, health: healthInterval}
}

// Publish sends e on the channel.
func (b *RedisBus) Publish(ctx context.Context, e Envelope) error {
	data, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode live update: %w", err)
	}
	if err := b.client.Publish(ctx, b.channel, data).Err(); err != nil {
		return fmt.Errorf("publish live update: %w", err)
	}
	return nil
}

// Subscribe opens a subscription and waits until Redis confirms it.
func (b *RedisBus) Subscribe(ctx context.Context) (Feed, error) {
	ps := b.client.Subscribe(ctx, b.channel)
	// A blocked read does not see a cancelled context; closing the subscription ends it.
	stop := context.AfterFunc(ctx, func() { _ = ps.Close() })
	defer stop()
	if _, err := ps.ReceiveTimeout(ctx, confirmTimeout); err != nil {
		_ = ps.Close() // the subscribe error is the one to report
		return nil, fmt.Errorf("subscribe to live updates: %w", err)
	}
	return &redisFeed{ps: ps, health: b.health}, nil
}

type redisFeed struct {
	ps     *redis.PubSub
	health time.Duration
}

func (f *redisFeed) Next(ctx context.Context) (Envelope, error) {
	stop := context.AfterFunc(ctx, func() { _ = f.ps.Close() })
	defer stop()
	pinged := false
	for {
		got, err := f.ps.ReceiveTimeout(ctx, f.health)
		if err != nil {
			var netErr net.Error
			if pinged || ctx.Err() != nil || !errors.As(err, &netErr) || !netErr.Timeout() {
				return Envelope{}, fmt.Errorf("receive live update: %w", err)
			}
			if err := f.ps.Ping(ctx); err != nil {
				return Envelope{}, fmt.Errorf("ping live update subscription: %w", err)
			}
			pinged = true
			continue
		}
		pinged = false
		msg, ok := got.(*redis.Message)
		if !ok {
			continue // a pong or a subscription notice
		}
		var e Envelope
		if json.Unmarshal([]byte(msg.Payload), &e) != nil {
			continue // not a cue; the text is not logged
		}
		return e, nil
	}
}

func (f *redisFeed) Close() error {
	if err := f.ps.Close(); err != nil && !errors.Is(err, redis.ErrClosed) {
		return fmt.Errorf("close live update subscription: %w", err)
	}
	return nil
}
