package metrics

import (
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// timingBuckets are the upper bounds, in seconds, of the queue timing histograms. They reach
// from 5 ms to 2 minutes, which is the lease length.
var timingBuckets = []float64{0.005, 0.025, 0.1, 0.5, 1, 2.5, 5, 15, 30, 60, 120}

// histogram is one latency histogram over a closed label set. The label sets are fixed at
// start-up, so a series can never come from input.
type histogram struct {
	label  string // label name, or "" for no label
	values []string
	mu     sync.Mutex
	series map[string]*histSeries
}

type histSeries struct {
	buckets []uint64
	count   uint64
	sum     float64
}

func newHistogram(label string, values []string) *histogram {
	h := &histogram{label: label, values: values, series: map[string]*histSeries{}}
	for _, v := range values {
		h.series[v] = &histSeries{buckets: make([]uint64, len(timingBuckets))}
	}
	return h
}

func (h *histogram) observe(value string, d time.Duration) {
	secs := d.Seconds()
	if secs < 0 {
		secs = 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.series[value]
	if s == nil {
		return
	}
	s.count++
	s.sum += secs
	for i, le := range timingBuckets {
		if secs <= le {
			s.buckets[i]++
			break
		}
	}
}

func (h *histogram) write(w io.Writer, name, help string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	writeHeader(w, name, help, "histogram")
	for _, v := range h.values {
		s := h.series[v]
		lbl, sep := "", ""
		if h.label != "" {
			lbl, sep = h.label+"="+strconv.Quote(v), ","
		}
		var cumulative uint64
		for i, le := range timingBuckets {
			cumulative += s.buckets[i]
			fmt.Fprintf(w, "%s_bucket{%s%sle=%q} %d\n", name, lbl, sep, trimFloat(le), cumulative)
		}
		fmt.Fprintf(w, "%s_bucket{%s%sle=\"+Inf\"} %d\n", name, lbl, sep, s.count)
		braces := ""
		if lbl != "" {
			braces = "{" + lbl + "}"
		}
		fmt.Fprintf(w, "%s_sum%s %s\n%s_count%s %d\n", name, braces, strconv.FormatFloat(s.sum, 'f', -1, 64), name, braces, s.count)
	}
}

// timings are the queue measures of milestone 48a.
type timings struct {
	queueWait, send *histogram
	claim           *histogram
	claimed         vector
	// seen is set by the first observation. Before it, nothing is written, so the output that the
	// Java service also renders stays the same (the shared fixture). Java has no timing series.
	seen atomic.Bool
}

func newTimings() timings {
	return timings{
		queueWait: newHistogram("channel", channelValues),
		send:      newHistogram("channel", channelValues),
		claim:     newHistogram("", []string{""}),
		claimed:   newVector(nil),
	}
}

// DeliveryTimed records the queue wait (from due to claimed) and the send time of one job.
// The queue wait is recorded only for a first attempt, so a retry back-off is not counted.
// A channel outside the closed set is counted as "other".
func (r *Registry) DeliveryTimed(channel string, queueWait, send time.Duration, firstAttempt bool) {
	if r == nil {
		return
	}
	r.tm.seen.Store(true)
	c := known(channelValues, channel, otherValue)
	if firstAttempt {
		r.tm.queueWait.observe(c, queueWait)
	}
	r.tm.send.observe(c, send)
}

// DeliveryClaimed records one claim statement: how long it took and how many jobs it returned.
func (r *Registry) DeliveryClaimed(took time.Duration, jobs int) {
	if r == nil {
		return
	}
	r.tm.seen.Store(true)
	r.tm.claim.observe("", took)
	if jobs > 0 {
		r.tm.claimed.add(uint64(jobs))
	}
}

func (t *timings) write(w io.Writer) {
	if !t.seen.Load() {
		return
	}
	t.queueWait.write(w, "delivery_queue_wait_seconds", "Time from due to claimed for the first attempt of a job, by channel.")
	t.send.write(w, "delivery_send_seconds", "Time to send one job, by channel.")
	t.claim.write(w, "delivery_claim_seconds", "Time of one claim statement.")
	t.claimed.write(w, "delivery_jobs_claimed_total", "Jobs returned by claim statements.")
}
