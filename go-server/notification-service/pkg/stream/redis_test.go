package stream

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// fakeRedis answers just enough of the protocol for pub/sub. On a subscribe it sends the
// confirmation and then extra. It answers a ping only when pong is true.
func fakeRedis(t *testing.T, extra string, pong bool) *redis.Client {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	serve := func(c net.Conn) {
		defer c.Close() //nolint:errcheck // test server
		buf := make([]byte, 4096)
		for {
			n, err := c.Read(buf)
			if err != nil {
				return
			}
			req, reply := strings.ToLower(string(buf[:n])), "+OK\r\n"
			switch {
			case strings.Contains(req, "hello"):
				reply = "-ERR unknown command\r\n"
			case strings.Contains(req, "subscribe"):
				reply = "*3\r\n$9\r\nsubscribe\r\n$2\r\nch\r\n:1\r\n" + extra
			case strings.Contains(req, "publish"):
				reply = ":0\r\n"
			case strings.Contains(req, "ping"):
				reply = ""
				if pong {
					reply = "*2\r\n$4\r\npong\r\n$0\r\n\r\n"
				}
			}
			if _, err := c.Write([]byte(reply)); err != nil {
				return
			}
		}
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	client := redis.NewClient(&redis.Options{
		Addr: l.Addr().String(), Protocol: 2, DisableIdentity: true,
		ContextTimeoutEnabled: true, MaxRetries: -1,
	})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func pushed(payload string) string {
	return fmt.Sprintf("*3\r\n$7\r\nmessage\r\n$2\r\nch\r\n$%d\r\n%s\r\n", len(payload), payload)
}

func TestRedisFeedSkipsGarbageAndReadsACue(t *testing.T) {
	cue := `{"origin":"o","message":{"type":"inbox"}}`
	bus := NewRedisBus(fakeRedis(t, pushed("not json")+pushed(cue), true), "ch")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := bus.Publish(ctx, Envelope{}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	f, err := bus.Subscribe(ctx)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer f.Close() //nolint:errcheck // test
	got, err := f.Next(ctx)
	if err != nil || got.Origin != "o" || got.Message.Type != TypeInbox {
		t.Fatalf("next = %+v, %v", got, err)
	}
}

func TestRedisFeedKeepsAQuietButLiveConnectionAndDropsADeadOne(t *testing.T) {
	for name, pong := range map[string]bool{"live": true, "dead": false} {
		t.Run(name, func(t *testing.T) {
			bus := NewRedisBus(fakeRedis(t, "", pong), "ch")
			bus.health = 50 * time.Millisecond
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			f, err := bus.Subscribe(ctx)
			if err != nil {
				t.Fatalf("subscribe: %v", err)
			}
			defer f.Close() //nolint:errcheck // test
			started := time.Now()
			if _, err := f.Next(ctx); err == nil {
				t.Fatal("next returned a cue from a silent server")
			}
			if waited := time.Since(started); (waited >= 900*time.Millisecond) != pong {
				t.Fatalf("feed ended after %v with pong=%v", waited, pong)
			}
		})
	}
}

func TestRedisBusFailsWhenRedisIsDown(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	defer client.Close() //nolint:errcheck // test
	bus := NewRedisBus(client, "ch")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := bus.Publish(ctx, Envelope{}); err == nil {
		t.Fatal("publish succeeded without Redis")
	}
	if _, err := bus.Subscribe(ctx); err == nil {
		t.Fatal("subscribe succeeded without Redis")
	}
}
