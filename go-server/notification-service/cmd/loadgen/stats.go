package main

import (
	"math"
	"sort"
	"sync"
	"time"
)

// Percentiles holds latency percentiles in milliseconds.
type Percentiles struct {
	Count int     `json:"count"`
	P50   float64 `json:"p50Ms"`
	P95   float64 `json:"p95Ms"`
	P99   float64 `json:"p99Ms"`
	Max   float64 `json:"maxMs"`
}

// percentile returns the nearest-rank percentile (0 to 100) of a sorted slice.
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	return sorted[rank-1]
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// summarize computes the percentiles of a set of latencies.
func summarize(samples []time.Duration) Percentiles {
	s := append([]time.Duration(nil), samples...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return Percentiles{Count: len(s), P50: ms(percentile(s, 50)), P95: ms(percentile(s, 95)),
		P99: ms(percentile(s, 99)), Max: ms(percentile(s, 100))}
}

// recorder collects the latency and the status of each request, by class.
type recorder struct {
	mu     sync.Mutex
	lat    map[string][]time.Duration
	status map[int]int
	errors int
	perTgt map[string]int
}

func newRecorder() *recorder {
	return &recorder{lat: map[string][]time.Duration{}, status: map[int]int{}, perTgt: map[string]int{}}
}

func (r *recorder) add(class, target string, code int, d time.Duration, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.perTgt[target]++
	if err != nil {
		r.errors++
		return
	}
	r.status[code]++
	r.lat[class] = append(r.lat[class], d)
}
