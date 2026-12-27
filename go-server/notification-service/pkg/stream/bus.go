package stream

import (
	"context"
	"errors"
	"sync"
)

// ChannelDefault is the bus channel of the console's workspace. The tenant is part of the name,
// so that a later hosted product can use one channel for each tenant.
const ChannelDefault = "stream:default"

// ErrFeedClosed is returned by Feed.Next after the feed was closed.
var ErrFeedClosed = errors.New("live update feed closed")

// Envelope is one cue as it travels between replicas. It holds no notification content.
type Envelope struct {
	// Origin identifies the replica that published, so that it can ignore its own cues.
	Origin  string  `json:"origin"`
	Message Message `json:"message"`
}

// Bus carries cues between replicas. It is fire and forget: a cue published while nobody
// listens is gone, which is harmless because the console also polls.
type Bus interface {
	// Publish sends e to every feed that is open now.
	Publish(ctx context.Context, e Envelope) error
	// Subscribe returns after the feed is live: it receives what is published from then on.
	Subscribe(ctx context.Context) (Feed, error)
}

// Feed is one replica's subscription to a Bus. One goroutine reads it.
type Feed interface {
	// Next waits for the next cue. It fails when ctx ends, the feed is closed or the
	// connection is lost; the feed is then finished and the caller subscribes again.
	Next(ctx context.Context) (Envelope, error)
	// Close ends the feed. It is safe to call more than once.
	Close() error
}

// MemoryBus is a Bus inside one process. Brokers that share it behave like replicas that
// share Redis.
type MemoryBus struct {
	mu    sync.Mutex
	feeds map[*memoryFeed]struct{}
}

// NewMemoryBus returns a bus without feeds.
func NewMemoryBus() *MemoryBus {
	return &MemoryBus{feeds: map[*memoryFeed]struct{}{}}
}

// Publish gives e to every open feed. A full feed loses its oldest cue.
func (b *MemoryBus) Publish(ctx context.Context, e Envelope) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for f := range b.feeds {
		offer(f.c, e)
	}
	return nil
}

// Subscribe opens a feed.
func (b *MemoryBus) Subscribe(ctx context.Context) (Feed, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := &memoryFeed{bus: b, c: make(chan Envelope, outboxSize), done: make(chan struct{})}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.feeds[f] = struct{}{}
	return f, nil
}

type memoryFeed struct {
	bus  *MemoryBus
	c    chan Envelope
	done chan struct{}
	once sync.Once
}

func (f *memoryFeed) Next(ctx context.Context) (Envelope, error) {
	select {
	case <-ctx.Done():
		return Envelope{}, ctx.Err()
	case <-f.done:
		return Envelope{}, ErrFeedClosed
	case e := <-f.c:
		return e, nil
	}
}

func (f *memoryFeed) Close() error {
	f.once.Do(func() {
		f.bus.mu.Lock()
		delete(f.bus.feeds, f)
		f.bus.mu.Unlock()
		close(f.done)
	})
	return nil
}
