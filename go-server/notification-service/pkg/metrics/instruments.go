package metrics

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// gaugeTimeout bounds the one gauge that does I/O at scrape time.
const gaugeTimeout = 2 * time.Second

// otherValue is what a delivery channel outside the closed set is counted as.
const otherValue = "other"

// noneValue is what a decision status outside the closed set is counted as.
const noneValue = "none"

// The closed label sets. Every series exists from start-up, at zero, and nothing outside these
// lists can ever become a label value.
var (
	decisionClasses  = []string{"background", "critical", "standard"}
	decisionStatuses = []string{"budget_exceeded", "delayed", "digest", "merged", noneValue, "queued", "sent"}
	budgetResults    = []string{"allowed", "exceeded", "unavailable"}
	inlineResults    = []string{"failed", "sent"}
	channelValues    = []string{"email", otherValue, "slack", "sms", "teams"}
	jobResults       = []string{"dead", "retry", "sent"}
	queueStatuses    = []string{"dead", "pending", "sending"}
)

// series is one labelled line of a counter.
type series struct {
	labels string // rendered once, for example `{channel="email",result="sent"}`
	n      atomic.Uint64
}

// vector is a counter over closed label sets. Its map is built once and only read afterwards,
// so counting is one lock-free atomic add.
type vector struct {
	order []*series
	byKey map[string]*series
}

func newVector(names []string, values ...[]string) vector {
	v := vector{byKey: map[string]*series{}}
	var walk func(depth int, picked []string)
	walk = func(depth int, picked []string) {
		if depth == len(names) {
			pairs := make([]string, len(names))
			for i, n := range names {
				pairs[i] = n + "=" + strconv.Quote(picked[i])
			}
			s := &series{}
			if len(pairs) > 0 {
				s.labels = "{" + strings.Join(pairs, ",") + "}"
			}
			v.order = append(v.order, s)
			v.byKey[strings.Join(picked, "|")] = s
			return
		}
		for _, value := range values[depth] {
			walk(depth+1, append(picked[:depth:depth], value))
		}
	}
	walk(0, nil)
	return v
}

// add counts n on the series of the label values; values outside the closed sets count nothing.
func (v vector) add(n uint64, values ...string) {
	if s := v.byKey[strings.Join(values, "|")]; s != nil {
		s.n.Add(n)
	}
}

func (v vector) write(w io.Writer, name, help string) {
	writeHeader(w, name, help, "counter")
	for _, s := range v.order {
		fmt.Fprintf(w, "%s%s %d\n", name, s.labels, s.n.Load())
	}
}

func writeHeader(w io.Writer, name, help, kind string) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
}

// known returns value when it is in the set, otherwise fallback.
func known(set []string, value, fallback string) string {
	if slices.Contains(set, value) {
		return value
	}
	return fallback
}

// instruments are the counters of what the service decided and delivered.
type instruments struct {
	decisions, budgetChecks, digests, digestEvents, inline, jobs, capped vector

	// rateLimited counts refused requests per route label. Its labels are not a fixed list, so it
	// is a map behind a lock; the caller passes only fixed route patterns.
	rateLimitedMu sync.Mutex
	rateLimited   map[string]uint64

	// queueDepth and spanStats are read at scrape time. They are set while wiring, before
	// the registry serves anything, and are never changed afterwards.
	queueDepth func(ctx context.Context) (map[string]int, error)
	spanStats  func() (sent, dropped, failed int64)
	// rulesRefused reports whether the rules service refused the stored rules; set while wiring.
	rulesRefused func() bool
	// readingDepth is held while one scrape reads the queue, so scrapes never stack reads (and
	// pooled database connections) that the pipeline needs.
	readingDepth atomic.Bool
}

func newInstruments() instruments {
	return instruments{
		decisions:    newVector([]string{"class", "status"}, decisionClasses, decisionStatuses),
		budgetChecks: newVector([]string{"result"}, budgetResults),
		digests:      newVector(nil),
		digestEvents: newVector(nil),
		inline:       newVector([]string{"result"}, inlineResults),
		jobs:         newVector([]string{"channel", "result"}, channelValues, jobResults),
		capped:       newVector([]string{"channel"}, channelValues),
	}
}

// Decided counts one decision the pipeline returned at ingest. A status outside the closed
// set is counted as "none"; a class outside it is not counted.
func (r *Registry) Decided(class, status string) {
	if r != nil {
		r.in.decisions.add(1, class, known(decisionStatuses, status, noneValue))
	}
}

// BudgetChecked counts one consultation of the attention budget: allowed, exceeded or
// unavailable.
func (r *Registry) BudgetChecked(result string) {
	if r != nil {
		r.in.budgetChecks.add(1, result)
	}
}

// InlineDelivered counts one finished inline delivery of a critical event.
func (r *Registry) InlineDelivered(ok bool) {
	if r == nil {
		return
	}
	result := "failed"
	if ok {
		result = "sent"
	}
	r.in.inline.add(1, result)
}

// DigestStored counts one stored digest and the events it covers.
func (r *Registry) DigestStored(events int) {
	if r != nil && events >= 0 {
		r.in.digests.add(1)
		r.in.digestEvents.add(uint64(events))
	}
}

// DeliveryAttempted counts one finished dispatcher attempt: sent, retry or dead. A channel
// outside the closed set is counted as "other".
func (r *Registry) DeliveryAttempted(channel, result string) {
	if r != nil {
		r.in.jobs.add(1, known(channelValues, channel, otherValue), result)
	}
}

// DeliveryCapped counts one job dead-lettered by a channel's daily cap.
func (r *Registry) DeliveryCapped(channel string) {
	if r != nil {
		r.in.capped.add(1, known(channelValues, channel, otherValue))
	}
}

// RateLimited counts one request refused by the rate limit. route must be a fixed route
// pattern, never the raw URL path, so label cardinality stays bounded.
func (r *Registry) RateLimited(route string) {
	if r == nil {
		return
	}
	r.in.rateLimitedMu.Lock()
	defer r.in.rateLimitedMu.Unlock()
	if r.in.rateLimited == nil {
		r.in.rateLimited = map[string]uint64{}
	}
	r.in.rateLimited[route]++
}

// writeRateLimited renders http_rate_limited_total. Nothing is written before the first
// refusal, like the other HTTP metrics.
func (in *instruments) writeRateLimited(w io.Writer) {
	in.rateLimitedMu.Lock()
	routes := make([]string, 0, len(in.rateLimited))
	for route := range in.rateLimited {
		routes = append(routes, route)
	}
	slices.Sort(routes)
	counts := make([]uint64, len(routes))
	for i, route := range routes {
		counts[i] = in.rateLimited[route]
	}
	in.rateLimitedMu.Unlock()
	if len(routes) == 0 {
		return
	}
	writeHeader(w, "http_rate_limited_total", "Requests refused by the rate limit, by route.", "counter")
	for i, route := range routes {
		fmt.Fprintf(w, "http_rate_limited_total{route=%q} %d\n", route, counts[i])
	}
}

// SetQueueDepth makes delivery_queue_jobs read the queue through fn at every scrape, with a
// timeout. Call it while wiring, before the registry is served.
func (r *Registry) SetQueueDepth(fn func(ctx context.Context) (map[string]int, error)) {
	r.in.queueDepth = fn
}

// SetRulesRefused makes rules_stored_list_refused read fn at every scrape. Without it the gauge is 0.
// Call it while wiring, before the registry is served.
func (r *Registry) SetRulesRefused(fn func() bool) {
	r.in.rulesRefused = fn
}

// SetSpanStats makes span_export_spans_total read the span exporter's counts at every scrape.
// Without it the three lines are zero. Call it while wiring, before the registry is served.
func (r *Registry) SetSpanStats(fn func() (sent, dropped, failed int64)) {
	r.in.spanStats = fn
}

// readDepth reads the queue unless another scrape is already reading it; then it reports false
// and the caller leaves the gauge out.
func (in *instruments) readDepth(ctx context.Context) (map[string]int, bool, error) {
	if in.queueDepth == nil || !in.readingDepth.CompareAndSwap(false, true) {
		return nil, false, nil
	}
	defer in.readingDepth.Store(false)
	gctx, cancel := context.WithTimeout(ctx, gaugeTimeout)
	defer cancel()
	depth, err := in.queueDepth(gctx)
	if err != nil {
		return nil, false, fmt.Errorf("read delivery queue depth: %w", err)
	}
	return depth, true, nil
}

// writeInstruments renders the decision and delivery metrics. The error is the queue gauge's:
// its lines are left out and everything else is still written.
func (r *Registry) writeInstruments(ctx context.Context, w io.Writer) error {
	in := &r.in
	in.decisions.write(w, "attention_decisions_total", "Decisions returned at ingest, by attention class and status.")
	in.budgetChecks.write(w, "attention_budget_checks_total", "Consultations of the attention budget, by result.")
	in.digests.write(w, "attention_digests_total", "Digests stored.")
	in.digestEvents.write(w, "attention_digest_events_total", "Events covered by stored digests.")
	in.inline.write(w, "delivery_inline_total", "Inline deliveries of critical events, by result.")
	in.jobs.write(w, "delivery_jobs_total", "Finished dispatcher attempts, by channel and result.")
	in.capped.write(w, "delivery_capped_total", "Jobs dead-lettered by the daily cap, by channel.")
	r.tm.write(w)

	refused := 0
	if in.rulesRefused != nil && in.rulesRefused() {
		refused = 1
	}
	writeHeader(w, "rules_stored_list_refused", "1 while the last check refused the stored rules, else 0.", "gauge")
	fmt.Fprintf(w, "rules_stored_list_refused %d\n", refused)

	var sent, dropped, failed int64
	if in.spanStats != nil {
		sent, dropped, failed = in.spanStats()
	}
	writeHeader(w, "span_export_spans_total", "Spans of the span exporter, by result.", "counter")
	fmt.Fprintf(w, "span_export_spans_total{result=\"dropped\"} %d\n", dropped)
	fmt.Fprintf(w, "span_export_spans_total{result=\"failed\"} %d\n", failed)
	fmt.Fprintf(w, "span_export_spans_total{result=\"sent\"} %d\n", sent)

	depth, ok, err := in.readDepth(ctx)
	if !ok {
		return err
	}
	writeHeader(w, "delivery_queue_jobs", "Unfinished and dead delivery jobs in the queue, by status.", "gauge")
	for _, status := range queueStatuses {
		fmt.Fprintf(w, "delivery_queue_jobs{status=%q} %d\n", status, depth[status])
	}
	return nil
}
