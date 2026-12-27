//go:build integration

package server

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/stream"
)

// TestStreamCueCrossesReplicasThroughRedis starts two services on one Redis. An event
// ingested on A must reach a console connected to B within the 2 s of the acceptance
// criterion. It needs TEST_REDIS_URL and is skipped without it.
func TestStreamCueCrossesReplicasThroughRedis(t *testing.T) {
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL not set")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	probe := redis.NewClient(opts)
	t.Cleanup(func() { _ = probe.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	replica := func() *httptest.Server {
		cfg, err := config.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		cfg.RedisURL, cfg.DatabaseURL, cfg.Address = url, "", "127.0.0.1:0"
		cfg.APIKey = testAPIKey
		s, err := NewServer(ctx, cfg, quietLogger())
		if err != nil {
			t.Fatalf("NewServer: %v", err)
		}
		runCtx, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- s.Run(runCtx) }()
		web := httptest.NewServer(s.Handler())
		t.Cleanup(func() {
			stop()
			if err := <-done; err != nil {
				t.Errorf("run: %v", err)
			}
			web.Close()
		})
		return web
	}
	a, b := replica(), replica()

	for {
		n, err := probe.PubSubNumSub(ctx, stream.ChannelDefault).Result()
		if err != nil {
			t.Fatalf("numsub: %v", err)
		}
		if n[stream.ChannelDefault] >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	request := func(method, url, body string) *http.Response {
		req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header = apiRequest(method, "/", body).Header
		resp, err := (&http.Client{}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	live := request(http.MethodGet, b.URL+"/api/stream", "")
	t.Cleanup(func() { _ = live.Body.Close() })
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		for sc := bufio.NewScanner(live.Body); sc.Scan(); {
			lines <- sc.Text()
		}
	}()
	await := func(want string) {
		deadline := time.After(2 * time.Second)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("stream ended before %q", want)
				}
				if strings.Contains(line, want) {
					return
				}
			case <-deadline:
				t.Fatalf("no %q within 2s", want)
			}
		}
	}
	await("event: ready")

	id := fmt.Sprintf("stream-%d", time.Now().UnixNano())
	resp := request(http.MethodPost, a.URL+"/api/events",
		fmt.Sprintf(`{"id":%q,"source":"test","eventType":"ping","title":%q}`, id, id))
	_ = resp.Body.Close()
	if resp.StatusCode >= http.StatusMultipleChoices {
		t.Fatalf("ingest = %d", resp.StatusCode)
	}
	await(`"type":"event"`)
}
