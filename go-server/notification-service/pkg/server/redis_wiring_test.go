package server

import (
	"bufio"
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/config"
)

// redisListener runs serve for every connection to a local listener and returns its address.
func redisListener(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var conns []net.Conn
		defer func() {
			for _, c := range conns {
				_ = c.Close()
			}
		}()
		for {
			c, err := ln.Accept()
			if err != nil {
				<-stop
				return
			}
			conns = append(conns, c)
			go serve(c)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		close(stop)
		<-done
	})
	return ln.Addr().String()
}

// answerPings speaks just enough of the Redis protocol to connect: PONG to PING, an error to
// everything else, which go-redis accepts from a server without HELLO.
func answerPings(c net.Conn) {
	r := bufio.NewReader(c)
	line := func() (string, error) {
		s, err := r.ReadString('\n')
		return strings.TrimSpace(s), err
	}
	for {
		header, err := line()
		if err != nil {
			return
		}
		args, err := strconv.Atoi(strings.TrimPrefix(header, "*"))
		if err != nil {
			return
		}
		command := ""
		for i := 0; i < args; i++ {
			if _, err := line(); err != nil { // the length of the argument
				return
			}
			value, err := line()
			if err != nil {
				return
			}
			if i == 0 {
				command = strings.ToUpper(value)
			}
		}
		reply := "-ERR unknown command\r\n"
		if command == "PING" {
			reply = "+PONG\r\n"
		}
		if _, err := io.WriteString(c, reply); err != nil {
			return
		}
	}
}

func redisServer(t *testing.T, url string) *Server {
	t.Helper()
	s := &Server{cfg: &config.Config{RedisURL: url}}
	t.Cleanup(func() {
		for _, closeFn := range s.closers {
			_ = closeFn()
		}
	})
	return s
}

func TestConnectRedisBuildsAClientThatObeysContextDeadlines(t *testing.T) {
	t.Run("plain", func(t *testing.T) {
		client, err := redisServer(t, "redis://"+redisListener(t, answerPings)).connectRedis(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !client.Options().ContextTimeoutEnabled {
			t.Fatal("ContextTimeoutEnabled is off")
		}
	})

	// go-redis's own TLS dialer would hold this for its 5 second dial timeout.
	t.Run("tls", func(t *testing.T) {
		silent := redisListener(t, func(net.Conn) {})
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := redisServer(t, "rediss://"+silent).connectRedis(ctx)
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("connect took %v, want under 1s", elapsed)
		}
		if err == nil {
			t.Fatal("connecting to a silent server must fail")
		}
	})
}
