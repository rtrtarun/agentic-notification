//go:build integration

package server

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"testing"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/db/dbtest"
)

// cuttableProxy forwards TCP connections to one server until cut. It stands for a server that
// restarts or fails over: the open connections drop and new ones fail until restore.
type cuttableProxy struct {
	listener net.Listener
	target   string

	mu    sync.Mutex
	down  bool
	conns []net.Conn
}

func newCuttableProxy(t *testing.T, target string) *cuttableProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	p := &cuttableProxy{listener: listener, target: target}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			p.forward(client, &wg)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		p.cut()
		wg.Wait()
	})
	return p
}

func (p *cuttableProxy) forward(client net.Conn, wg *sync.WaitGroup) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		_ = client.Close()
		return
	}
	server, err := net.Dial("tcp", p.target)
	if err != nil {
		_ = client.Close()
		return
	}
	p.conns = append(p.conns, client, server)
	for _, pair := range [][2]net.Conn{{client, server}, {server, client}} {
		wg.Add(1)
		go func(to, from net.Conn) {
			defer wg.Done()
			_, _ = io.Copy(to, from)
			_ = to.Close()
		}(pair[0], pair[1])
	}
}

func (p *cuttableProxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = true
	for _, conn := range p.conns {
		_ = conn.Close()
	}
	p.conns = nil
}

func (p *cuttableProxy) restore() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = false
}

// through returns raw with its host replaced by the proxy's address.
func (p *cuttableProxy) through(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse URL: %v", err)
	}
	u.Host = p.listener.Addr().String()
	return u.String()
}

func hostOf(t *testing.T, raw, defaultPort string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse URL: %v", err)
	}
	if u.Port() == "" {
		return net.JoinHostPort(u.Hostname(), defaultPort)
	}
	return u.Host
}

func p1Body(key string) string {
	return notifyBody(key, "task.updated", func(m map[string]any) { payloadOf(m)["priority"] = "p1_critical" })
}

// The critical path while Redis restarts (milestone 49a): dedup fails open, and a critical event is
// delivered inline.
func TestCriticalIsDeliveredWhileRedisIsDown(t *testing.T) {
	redisURL := os.Getenv("TEST_REDIS_URL")
	if u, err := url.Parse(redisURL); err != nil || u.Scheme != "redis" {
		t.Skip("TEST_REDIS_URL is not set to a redis:// address; the test forwards plain TCP")
	}
	proxy := newCuttableProxy(t, hostOf(t, redisURL, "6379"))
	proxied := proxy.through(t, redisURL)
	_, databaseURL := dbtest.OpenIsolatedURL(t)
	e := newNotifyEnv(t, func(c *config.Config) {
		c.DatabaseURL, c.RedisURL = databaseURL, proxied
		c.AttentionBudgetPerHour = 10
	})
	e.setUpTaskify(t)

	proxy.cut()
	crit := e.notify(t, p1Body("redis-down"), http.StatusAccepted)
	if crit.AttentionClass != "critical" || crit.DecisionStatus != "sent" || len(e.mail.sent()) != 1 {
		t.Fatalf("critical = %+v, %d mails", crit, len(e.mail.sent()))
	}
	standard := e.notify(t, notifyBody("redis-down-standard", "task.assigned", nil), http.StatusAccepted)
	if standard.DecisionStatus != "queued" {
		t.Errorf("standard = %+v, want queued: dedup and budget fail open", standard)
	}

	proxy.restore()
	after := e.notify(t, p1Body("redis-back"), http.StatusAccepted)
	if after.DecisionStatus != "sent" || len(e.mail.sent()) != 2 {
		t.Fatalf("after the restart = %+v, %d mails", after, len(e.mail.sent()))
	}
}

// The critical path while the database restarts or fails over (milestone 49a): the answer is a
// delivery or a 5xx, never a 2xx without a delivery, and the sender's retry delivers.
func TestCriticalIsNeverAcceptedWithoutDeliveryWhileTheDatabaseIsDown(t *testing.T) {
	_, databaseURL := dbtest.OpenIsolatedURL(t)
	if u, err := url.Parse(databaseURL); err != nil || u.Query().Get("sslmode") != "disable" {
		t.Skip("the test forwards plain TCP; it needs sslmode=disable")
	}
	proxy := newCuttableProxy(t, hostOf(t, databaseURL, "5432"))
	proxied := proxy.through(t, databaseURL)
	e := newNotifyEnv(t, func(c *config.Config) { c.DatabaseURL = proxied })
	e.setUpTaskify(t)

	proxy.cut()
	rr := e.do(http.MethodPost, "/v1/notify", p1Body("database-down"))
	delivered := len(e.mail.sent())
	if rr.Code < http.StatusInternalServerError && (rr.Code >= http.StatusMultipleChoices || delivered == 0) {
		t.Fatalf("database down: status %d with %d mails, want a delivery or a 5xx", rr.Code, delivered)
	}

	proxy.restore()
	retry := e.do(http.MethodPost, "/v1/notify", p1Body("database-down"))
	var answer notifyAnswer
	if err := json.Unmarshal(retry.Body.Bytes(), &answer); err != nil || retry.Code >= http.StatusMultipleChoices {
		t.Fatalf("retry = %d %s", retry.Code, retry.Body.String())
	}
	if len(e.mail.sent()) < 1 {
		t.Fatalf("after the retry no mail was sent: %+v", answer)
	}
}
