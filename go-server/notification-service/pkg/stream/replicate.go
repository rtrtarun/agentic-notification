package stream

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"sync"
	"time"
)

const (
	// outboxSize is how many cues may wait for the bus before the oldest is dropped.
	outboxSize = 256
	// publishTimeout bounds one publish to the bus.
	publishTimeout = 2 * time.Second
	// minRetryDelay and maxRetryDelay bound the back-off between subscription attempts.
	minRetryDelay = 500 * time.Millisecond
	maxRetryDelay = 30 * time.Second
	originBytes   = 8
)

// replication is the state of a broker that shares cues with other replicas.
type replication struct {
	bus      Bus
	logger   *slog.Logger
	origin   string
	outbox   chan Message
	retryMin time.Duration
	retryMax time.Duration
}

// WithBus shares cues with other replicas through bus. Call it before the broker is used,
// then call Run. Publish still delivers to local clients at once, so a failed bus leaves
// each replica as it is without one.
func (b *Broker) WithBus(bus Bus, logger *slog.Logger) *Broker {
	id := make([]byte, originBytes)
	_, _ = rand.Read(id) // crypto/rand does not fail on the supported platforms
	b.mu.Lock()
	defer b.mu.Unlock()
	b.remote = &replication{
		bus: bus, logger: logger, origin: hex.EncodeToString(id),
		outbox: make(chan Message, outboxSize), retryMin: minRetryDelay, retryMax: maxRetryDelay,
	}
	return b
}

// Run sends local cues to the bus and delivers the cues of other replicas, until ctx ends.
// It returns at once when the broker has no bus.
func (b *Broker) Run(ctx context.Context) {
	b.mu.Lock()
	r := b.remote
	b.mu.Unlock()
	if r == nil {
		return
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.forward(ctx)
	}()
	b.receive(ctx, r)
	wg.Wait()
}

// forward publishes the waiting cues one at a time. A failed cue is dropped, not retried.
func (r *replication) forward(ctx context.Context) {
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-r.outbox:
			sendCtx, cancel := context.WithTimeout(ctx, publishTimeout)
			err := r.bus.Publish(sendCtx, Envelope{Origin: r.origin, Message: m})
			cancel()
			// One line for each outage, not one for each event.
			if err != nil && !failing && ctx.Err() == nil {
				r.logger.Warn("live updates do not reach other replicas", "error", err)
			}
			failing = err != nil
		}
	}
}

// receive keeps one subscription open, with back-off between attempts.
func (b *Broker) receive(ctx context.Context, r *replication) {
	delay := r.retryMin
	for ctx.Err() == nil {
		feed, err := r.bus.Subscribe(ctx)
		if err == nil {
			delay = r.retryMin
			err = b.consume(ctx, r.origin, feed)
			if closeErr := feed.Close(); closeErr != nil {
				r.logger.Debug("close live update subscription", "error", closeErr)
			}
		}
		if ctx.Err() != nil {
			return
		}
		r.logger.Warn("live update subscription lost", "error", err, "retry_in", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, r.retryMax)
	}
}

// consume delivers the cues of other replicas to local clients until the feed fails.
func (b *Broker) consume(ctx context.Context, origin string, feed Feed) error {
	for {
		e, err := feed.Next(ctx)
		if err != nil {
			return err
		}
		if e.Origin == origin {
			continue // already delivered by Publish
		}
		if e.Message.Type != TypeEvent && e.Message.Type != TypeInbox {
			continue
		}
		b.mu.Lock()
		b.fanOut(e.Message)
		b.mu.Unlock()
	}
}

// offer puts v into c without blocking. A full channel loses its oldest value.
func offer[T any](c chan T, v T) {
	select {
	case c <- v:
	default:
		select {
		case <-c:
		default:
		}
		select {
		case c <- v:
		default:
		}
	}
}
