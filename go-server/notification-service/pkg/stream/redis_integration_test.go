//go:build integration

package stream_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/agentpulse/notification-service/pkg/stream"
)

// TestRedisBusContract runs the shared contract on a real Redis. It needs TEST_REDIS_URL
// (CI provides one) and is skipped without it.
func TestRedisBusContract(t *testing.T) {
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL not set")
	}
	client := func(t *testing.T) *redis.Client {
		opts, err := redis.ParseURL(url)
		if err != nil {
			t.Fatal(err)
		}
		opts.ContextTimeoutEnabled = true
		c := redis.NewClient(opts)
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	n := 0
	busContract(t, func(t *testing.T) (stream.Bus, stream.Bus) {
		n++
		// Its own channel, so no other test or service hears these cues.
		channel := fmt.Sprintf("stream:test:%d:%d", time.Now().UnixNano(), n)
		a, b := client(t), client(t)
		if err := a.Ping(context.Background()).Err(); err != nil {
			t.Fatalf("ping: %v", err)
		}
		return stream.NewRedisBus(a, channel), stream.NewRedisBus(b, channel)
	})
}
