package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/config"
	"github.com/agentpulse/notification-service/pkg/delivery"
)

// depthStore overrides the queue depth of a real store.
type depthStore struct {
	delivery.Store
	depth func(ctx context.Context) (map[delivery.Status]int, error)
}

func (d depthStore) Depth(ctx context.Context) (map[delivery.Status]int, error) { return d.depth(ctx) }

func scrape(s *Server) (int, string) {
	rr := call(s, http.MethodGet, "/metrics", "", withKey)
	return rr.Code, rr.Body.String()
}

func TestMetricsAnswersOnlyGet(t *testing.T) {
	s := newDeliveryServer(t, nil)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodHead, http.MethodPatch} {
		rr := call(s, method, "/metrics", "", withKey)
		if rr.Code != http.StatusMethodNotAllowed || rr.Header().Get("Allow") != http.MethodGet {
			t.Errorf("%s = %d, Allow %q", method, rr.Code, rr.Header().Get("Allow"))
		}
	}
}

func TestMetricsShowTheQueueAndTheDecisions(t *testing.T) {
	s := newDeliveryServer(t, func(c *config.Config) { c.AttentionBudgetPerHour = 1 })
	pullRequest(s, 1)
	pullRequest(s, 2)
	webhook(s, "security_advisory", "sec-1", securityPayload)
	code, body := scrape(s)
	if code != http.StatusOK {
		t.Fatalf("code = %d", code)
	}
	for _, want := range []string{
		`attention_decisions_total{class="critical",status="sent"} 1`,
		`attention_decisions_total{class="standard",status="budget_exceeded"} 1`,
		`attention_budget_checks_total{result="exceeded"} 1`,
		`delivery_inline_total{result="sent"} 1`,
		`delivery_queue_jobs{status="pending"} 1`,
		`span_export_spans_total{result="sent"} 0`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
}

func TestMetricsKeepAnsweringWhenTheQueueCannotBeRead(t *testing.T) {
	s := newDeliveryServer(t, nil)
	s.metrics.SetQueueDepth(queueDepth(depthStore{Store: s.deliveryStore, depth: func(context.Context) (map[delivery.Status]int, error) {
		return nil, errors.New("connection refused")
	}}))
	code, body := scrape(s)
	if code != http.StatusOK || strings.Contains(body, "delivery_queue_jobs") || !strings.Contains(body, "attention_decisions_total") {
		t.Fatalf("code = %d body:\n%s", code, body)
	}
}

// A scrape stuck on the database must not hold up a critical event.
func TestASlowScrapeDoesNotDelayACriticalEvent(t *testing.T) {
	s := newDeliveryServer(t, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	s.metrics.SetQueueDepth(queueDepth(depthStore{Store: s.deliveryStore, depth: func(context.Context) (map[delivery.Status]int, error) {
		close(entered)
		<-release
		return nil, nil
	}}))
	scraped := make(chan int, 1)
	go func() {
		code, _ := scrape(s)
		scraped <- code
	}()
	<-entered

	answered := make(chan string, 1)
	go func() {
		answered <- webhook(s, "security_advisory", "sec-slow", securityPayload).Body.String()
	}()
	select {
	case body := <-answered:
		if !strings.Contains(body, `"status":"sent"`) {
			t.Errorf("body = %s", body)
		}
	case <-time.After(5 * time.Second):
		t.Error("the critical webhook waited for the scrape")
	}
	close(release)
	if code := <-scraped; code != http.StatusOK {
		t.Errorf("scrape = %d", code)
	}
}

func TestMetricsShowTheSpanExportersCounts(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	t.Cleanup(collector.Close)
	s := newDeliveryServer(t, func(c *config.Config) {
		c.OTLPEndpoint, c.OTELExportBatch, c.OTELExportBuffer = collector.URL, 1, 16
	})
	t.Cleanup(func() { _ = s.closeAll() })
	webhook(s, "security_advisory", "sec-span", securityPayload)
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, body := scrape(s)
		if !strings.Contains(body, `span_export_spans_total{result="sent"} 0`) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no span counted:\n%s", body)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Scrapes must not stack queue reads: each one holds a pooled connection the pipeline needs.
func TestConcurrentScrapesDoNotStackQueueReads(t *testing.T) {
	s := newDeliveryServer(t, nil)
	var reads atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	s.metrics.SetQueueDepth(queueDepth(depthStore{Store: s.deliveryStore, depth: func(context.Context) (map[delivery.Status]int, error) {
		if reads.Add(1) == 1 {
			close(entered)
			<-release
		}
		return nil, nil
	}}))
	scraped := make(chan string, 1)
	go func() {
		_, body := scrape(s)
		scraped <- body
	}()
	<-entered

	code, body := scrape(s)
	if code != http.StatusOK || strings.Contains(body, "delivery_queue_jobs") || !strings.Contains(body, "attention_decisions_total") {
		t.Errorf("second scrape = %d:\n%s", code, body)
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("queue reads = %d, want 1", n)
	}
	close(release)
	if first := <-scraped; !strings.Contains(first, "delivery_queue_jobs") {
		t.Error("the first scrape lost its gauge")
	}
	// The read is free again for the next scrape.
	if _, body := scrape(s); !strings.Contains(body, "delivery_queue_jobs") || reads.Load() != 2 {
		t.Errorf("a later scrape must read again, reads = %d", reads.Load())
	}
}
