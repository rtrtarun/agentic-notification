package metrics

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/event"
)

const (
	fixturePath   = "../../../../docs/contract/providers/metrics-render.txt"
	metricsDoc    = "../../../../docs/metrics.md"
	dashboardPath = "../../../../deploy/grafana/attention-overview.json"
)

// fixedRegistry is the registry behind the shared render fixture. A second implementation
// records the same calls and must render the same bytes.
func fixedRegistry() *Registry {
	r := NewRegistry()
	r.NotificationAccepted()
	r.CallbackDead()
	r.ObserveRequest("/notify", 202, 50*time.Microsecond)
	r.ObserveRequest("/webhooks/github", 202, 3*time.Millisecond)
	r.ObserveRequest("/webhooks/github", 200, 200*time.Millisecond)
	r.Decided("critical", "sent")
	r.Decided("standard", "queued")
	r.Decided("standard", "queued")
	r.BudgetChecked("allowed")
	r.DigestStored(4)
	r.InlineDelivered(true)
	r.InlineDelivered(false)
	r.DeliveryAttempted("email", "retry")
	r.DeliveryAttempted("callback", "dead")
	r.DeliveryCapped("sms")
	r.SetSpanStats(func() (int64, int64, int64) { return 7, 2, 1 })
	r.SetRulesRefused(func() bool { return true })
	r.SetQueueDepth(func(context.Context) (map[string]int, error) {
		return map[string]int{"pending": 3, "dead": 1, "sent": 9}, nil
	})
	return r
}

func TestRenderMatchesTheSharedFixture(t *testing.T) {
	want, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := render(fixedRegistry()); got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Fatalf("render differs from %s:\n%s", fixturePath, got)
	}
}

func TestInstrumentCountsAndClosedLabelSets(t *testing.T) {
	r := fixedRegistry()
	r.Decided("standard", "something-new") // unknown status
	r.Decided("tenant-acme", "sent")       // unknown class
	r.BudgetChecked("user@example.com")
	r.DeliveryAttempted("pager", "sent")
	r.DeliveryAttempted("email", "exploded")
	r.DeliveryCapped("pager")
	out := render(r)
	for _, want := range []string{
		`attention_decisions_total{class="critical",status="sent"} 1`,
		`attention_decisions_total{class="standard",status="queued"} 2`,
		`attention_decisions_total{class="standard",status="none"} 1`,
		`attention_decisions_total{class="background",status="merged"} 0`,
		`attention_budget_checks_total{result="allowed"} 1`,
		`attention_digests_total 1`,
		`attention_digest_events_total 4`,
		`delivery_inline_total{result="sent"} 1`,
		`delivery_inline_total{result="failed"} 1`,
		`delivery_jobs_total{channel="email",result="retry"} 1`,
		`delivery_jobs_total{channel="other",result="dead"} 1`,
		`delivery_jobs_total{channel="other",result="sent"} 1`,
		`delivery_capped_total{channel="sms"} 1`,
		`delivery_capped_total{channel="other"} 1`,
		`delivery_queue_jobs{status="pending"} 3`,
		`delivery_queue_jobs{status="sending"} 0`,
		`delivery_queue_jobs{status="dead"} 1`,
		`span_export_spans_total{result="dropped"} 2`,
		`# TYPE delivery_queue_jobs gauge`,
		`# TYPE span_export_spans_total counter`,
	} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("output missing %q", want)
		}
	}
	for _, never := range []string{"tenant", "example.com", "pager", "something-new", "exploded", `status="sent"} 9`} {
		if strings.Contains(out, never) {
			t.Errorf("output must not contain %q", never)
		}
	}
}

func TestSpanCountsAreShownWhenExportIsOff(t *testing.T) {
	out := render(NewRegistry())
	for _, result := range []string{"sent", "dropped", "failed"} {
		if !strings.Contains(out, `span_export_spans_total{result="`+result+`"} 0`) {
			t.Errorf("missing %s", result)
		}
	}
	if strings.Contains(out, "delivery_queue_jobs") {
		t.Error("no queue source means no gauge lines")
	}
}

func TestAFailingGaugeLeavesOutOnlyTheGauge(t *testing.T) {
	r := NewRegistry()
	r.InlineDelivered(true)
	down := errors.New("database is down")
	r.SetQueueDepth(func(ctx context.Context) (map[string]int, error) {
		if d, ok := ctx.Deadline(); !ok || time.Until(d) > gaugeTimeout {
			t.Error("the gauge read must have a timeout")
		}
		return nil, down
	})
	var b strings.Builder
	err := r.WritePrometheus(context.Background(), &b)
	if !errors.Is(err, down) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(b.String(), "delivery_queue_jobs") || !strings.Contains(b.String(), `delivery_inline_total{result="sent"} 1`) {
		t.Fatalf("output:\n%s", b.String())
	}
}

func TestNilRegistryIgnoresRecorderCalls(t *testing.T) {
	var r *Registry
	r.Decided("critical", "sent")
	r.BudgetChecked("allowed")
	r.InlineDelivered(true)
	r.DigestStored(1)
	r.DeliveryAttempted("email", "sent")
	r.DeliveryCapped("sms")
}

func TestConcurrentCounting(t *testing.T) {
	r := NewRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				r.Decided("critical", "sent")
				_ = render(r)
			}
		}()
	}
	wg.Wait()
	if !strings.Contains(render(r), `attention_decisions_total{class="critical",status="sent"} 800`) {
		t.Fatal("lost increments")
	}
}

func TestEveryPipelineDecisionHasASeries(t *testing.T) {
	r := NewRegistry()
	for _, class := range []string{event.AttentionCritical, event.AttentionStandard, event.AttentionBackground} {
		for _, status := range []string{event.DecisionSent, event.DecisionQueued, event.DecisionMerged, event.DecisionDigest, event.DecisionDelayed, event.DecisionBudgetExceeded} {
			r.Decided(class, status)
			if want := `attention_decisions_total{class="` + class + `",status="` + status + `"} 1`; !strings.Contains(render(r), want) {
				t.Errorf("missing %s", want)
			}
		}
	}
}

// documented reads the metric names and types from the table of docs/metrics.md.
func documented(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(metricsDoc)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z_]+)` \\| (counter|gauge|histogram) \\|").FindAllStringSubmatch(string(raw), -1) {
		out[m[1]] = m[2]
	}
	return out
}

func TestEveryRenderedMetricIsDocumented(t *testing.T) {
	rendered := map[string]string{}
	// The rate-limit counter is Go only until milestone 45e, so it is not in the shared fixture.
	r := fixedRegistry()
	r.RateLimited("/notify")
	// The queue timing series are Go only and appear after the first observation.
	r.DeliveryClaimed(time.Millisecond, 1)
	r.DeliveryTimed("email", time.Second, time.Millisecond, true)
	for _, m := range regexp.MustCompile(`(?m)^# TYPE (\S+) (\S+)$`).FindAllStringSubmatch(render(r), -1) {
		rendered[m[1]] = m[2]
	}
	doc := documented(t)
	for name, kind := range rendered {
		if doc[name] != kind {
			t.Errorf("%s (%s) is not in the docs/metrics.md table with that type", name, kind)
		}
	}
	for name := range doc {
		if _, ok := rendered[name]; !ok {
			t.Errorf("docs/metrics.md documents %s, which is not rendered", name)
		}
	}
}

func TestDashboardQueriesUseOnlyDocumentedMetrics(t *testing.T) {
	raw, err := os.ReadFile(dashboardPath)
	if err != nil {
		t.Fatal(err)
	}
	var dashboard struct {
		Panels []struct {
			Title   string `json:"title"`
			Targets []struct {
				Expr string `json:"expr"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(raw, &dashboard); err != nil {
		t.Fatalf("dashboard is not JSON: %v", err)
	}
	allowed := map[string]bool{}
	for name, kind := range documented(t) {
		if kind == "histogram" {
			allowed[name+"_bucket"], allowed[name+"_sum"], allowed[name+"_count"] = true, true, true
			continue
		}
		allowed[name] = true
	}
	// Selectors, ranges, strings and grouping clauses hold label names, not metric names.
	noise := regexp.MustCompile(`\{[^}]*\}|\[[^\]]*\]|"[^"]*"|\b(by|without|on|ignoring)\s*\([^)]*\)`)
	// An identifier followed by "(" is a function.
	identifier := regexp.MustCompile(`\b([a-zA-Z_:][a-zA-Z0-9_:]*)\b(\s*\()?`)
	keywords := map[string]bool{"sum": true, "max": true, "and": true, "or": true, "unless": true, "offset": true, "bool": true}
	queries := 0
	for _, panel := range dashboard.Panels {
		if len(panel.Targets) == 0 {
			t.Errorf("panel %q has no query", panel.Title)
		}
		for _, target := range panel.Targets {
			queries++
			found := 0
			for _, m := range identifier.FindAllStringSubmatch(noise.ReplaceAllString(target.Expr, " "), -1) {
				if m[2] != "" || keywords[m[1]] {
					continue
				}
				found++
				if !allowed[m[1]] {
					t.Errorf("panel %q uses %q, which docs/metrics.md does not document", panel.Title, m[1])
				}
			}
			if found == 0 {
				t.Errorf("panel %q: no metric found in %q", panel.Title, target.Expr)
			}
		}
	}
	if queries == 0 {
		t.Fatal("the dashboard has no queries")
	}
}

func TestRateLimitedCountsByRouteAndShowsNothingBeforeTheFirst(t *testing.T) {
	r := NewRegistry()
	if strings.Contains(render(r), "http_rate_limited_total") {
		t.Fatal("no series before the first refusal")
	}
	r.RateLimited("/notify")
	r.RateLimited("/api/events")
	r.RateLimited("/notify")
	want := "# TYPE http_rate_limited_total counter\n" +
		`http_rate_limited_total{route="/api/events"} 1` + "\n" +
		`http_rate_limited_total{route="/notify"} 2` + "\n"
	if out := render(r); !strings.Contains(out, want) {
		t.Fatalf("missing %q in\n%s", want, out)
	}
	var none *Registry
	none.RateLimited("/notify")
}

func TestTheRefusedRulesGauge(t *testing.T) {
	r := NewRegistry()
	if out := render(r); !strings.Contains(out, "# TYPE rules_stored_list_refused gauge\nrules_stored_list_refused 0\n") {
		t.Fatalf("without a setter the gauge is 0:\n%s", out)
	}
	r.SetRulesRefused(func() bool { return true })
	if out := render(r); !strings.Contains(out, "\nrules_stored_list_refused 1\n") {
		t.Fatalf("with a refused list the gauge is 1:\n%s", out)
	}
}

func TestQueueTimingSeries(t *testing.T) {
	r := NewRegistry()
	if strings.Contains(render(r), "delivery_queue_wait_seconds") {
		t.Fatal("no timing series before the first observation")
	}
	r.DeliveryTimed("email", 3*time.Second, 120*time.Millisecond, true)
	r.DeliveryTimed("email", 50*time.Second, 10*time.Millisecond, false) // a retry: no queue wait
	r.DeliveryTimed("carrier-pigeon", time.Second, time.Second, true)    // counted as other
	r.DeliveryClaimed(7*time.Millisecond, 3)
	r.DeliveryClaimed(time.Millisecond, 0)
	r.DeliveryTimed("email", -time.Second, 0, true) // a negative value counts as 0
	out := render(r)
	for _, want := range []string{
		`delivery_queue_wait_seconds_count{channel="email"} 2`,
		`delivery_queue_wait_seconds_bucket{channel="email",le="5"} 2`,
		`delivery_queue_wait_seconds_count{channel="other"} 1`,
		`delivery_send_seconds_count{channel="email"} 3`,
		`delivery_claim_seconds_count 2`,
		`delivery_claim_seconds_bucket{le="0.025"} 2`,
		`delivery_jobs_claimed_total 3`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	var none *Registry
	none.DeliveryTimed("email", 0, 0, true)
	none.DeliveryClaimed(0, 0)
}
