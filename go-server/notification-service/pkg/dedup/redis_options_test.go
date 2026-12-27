package dedup

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// silentServer accepts connections and never answers, so a TLS handshake with it never ends.
func silentServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return ln.Addr().String()
}

func TestRedisOptionsBoundAHangingTLSServer(t *testing.T) {
	opts, err := RedisOptions("rediss://" + silentServer(t))
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(opts)
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = NewRedisStore(client).SetNX(ctx, "k", "v", time.Minute)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("SetNX took %v, want under 500ms", elapsed)
	}
	if err == nil {
		t.Fatal("SetNX on a silent server must fail")
	}
}
