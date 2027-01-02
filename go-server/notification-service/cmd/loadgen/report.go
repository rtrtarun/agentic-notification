package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// Report is the JSON result of one run.
type Report struct {
	Rate        float64                `json:"ratePerSecond"`
	DurationSec float64                `json:"durationSeconds"`
	Targets     []string               `json:"targets"`
	Sent        int                    `json:"arrivals"`
	Errors      int                    `json:"transportErrors"`
	Status      map[int]int            `json:"statusCodes"`
	PerTarget   map[string]int         `json:"perTarget"`
	Latency     map[string]Percentiles `json:"answerLatencyByClass"`
	Database    *DBReport              `json:"database,omitempty"`
	Problems    []string               `json:"problems,omitempty"`
}

// DBReport is what the database shows for the run. Queue wait is from due to claimed;
// due to sent is until the job is marked sent.
type DBReport struct {
	SentJobs          int     `json:"sentJobs"`
	DeadJobs          int     `json:"deadJobs"`
	SendsPerSecond    float64 `json:"sendsPerSecond"`
	QueueWaitP50Sec   float64 `json:"queueWaitP50Seconds"`
	QueueWaitP95Sec   float64 `json:"queueWaitP95Seconds"`
	QueueWaitP99Sec   float64 `json:"queueWaitP99Seconds"`
	DueToSentP95Sec   float64 `json:"dueToSentP95Seconds"`
	ClaimMeanMs       float64 `json:"claimMeanMs"`
	ClaimMaxMs        float64 `json:"claimMaxMs"`
	ClaimTotalShare   float64 `json:"claimShareOfDbTime"`
	CriticalQueueRows int     `json:"criticalQueuedRows"`
}

func buildReport(rate float64, d time.Duration, targets []string, sent int, rec *recorder) Report {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	rep := Report{Rate: rate, DurationSec: d.Seconds(), Targets: targets, Sent: sent, Errors: rec.errors,
		Status: map[int]int{}, PerTarget: map[string]int{}, Latency: map[string]Percentiles{}}
	for k, v := range rec.status {
		rep.Status[k] = v
	}
	for k, v := range rec.perTgt {
		rep.PerTarget[k] = v
	}
	for class, s := range rec.lat {
		rep.Latency[class] = summarize(s)
	}
	return rep
}

// check adds a problem for each result that breaks the run: transport errors, a non-accepted
// status, or critical rows in the queue.
func (r *Report) check() {
	if r.Errors > 0 {
		r.Problems = append(r.Problems, fmt.Sprintf("%d requests failed in transport", r.Errors))
	}
	for code, n := range r.Status {
		if code != 200 && code != 202 {
			r.Problems = append(r.Problems, fmt.Sprintf("%d answers with status %d", n, code))
		}
	}
	if r.Database != nil && r.Database.CriticalQueueRows > 0 {
		r.Problems = append(r.Problems, fmt.Sprintf("%d critical rows are in delivery_jobs that are not direct", r.Database.CriticalQueueRows))
	}
}

func (r Report) write(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// consoleTenant is the tenant of the console, the only one that the bench sends to.
const consoleTenant = "default"

// Queue wait uses lease_until minus the lease length as the claim time. It counts only jobs
// sent on the first attempt.
const queueSQL = `
SELECT
  COUNT(*) FILTER (WHERE status = 'sent'),
  COUNT(*) FILTER (WHERE status = 'dead'),
  COALESCE(percentile_cont(0.50) WITHIN GROUP (ORDER BY w) FILTER (WHERE status = 'sent' AND attempts = 1), 0),
  COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY w) FILTER (WHERE status = 'sent' AND attempts = 1), 0),
  COALESCE(percentile_cont(0.99) WITHIN GROUP (ORDER BY w) FILTER (WHERE status = 'sent' AND attempts = 1), 0),
  COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY s) FILTER (WHERE status = 'sent'), 0),
  COUNT(*) FILTER (WHERE class = 'critical' AND NOT direct)
FROM (
  SELECT status, attempts, class, direct,
    EXTRACT(EPOCH FROM (lease_until - make_interval(secs => $2) - next_attempt_at)) AS w,
    EXTRACT(EPOCH FROM (updated_at - next_attempt_at)) AS s
  FROM delivery_jobs WHERE created_at >= $1 AND tenant_id = $3
) q`

// The claim statement is the one with SKIP LOCKED. pg_stat_statements keeps the mean and the
// maximum, not a percentile, so the report gives both. Run.sh resets the statistics at the start.
const claimSQL = `
SELECT COALESCE(SUM(calls) FILTER (WHERE query ILIKE '%SKIP LOCKED%'), 0),
       COALESCE(SUM(total_exec_time) FILTER (WHERE query ILIKE '%SKIP LOCKED%'), 0),
       COALESCE(MAX(max_exec_time) FILTER (WHERE query ILIKE '%SKIP LOCKED%'), 0),
       COALESCE(SUM(total_exec_time), 0)
FROM pg_stat_statements WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())`

// readDatabase reads the run from PostgreSQL. The window starts at the run start.
func readDatabase(ctx context.Context, db *sql.DB, start time.Time, d, lease time.Duration) (*DBReport, error) {
	out := &DBReport{}
	var p50, p95, p99, s95 float64
	err := db.QueryRowContext(ctx, queueSQL, start, lease.Seconds(), consoleTenant).Scan(&out.SentJobs, &out.DeadJobs,
		&p50, &p95, &p99, &s95, &out.CriticalQueueRows)
	if err != nil {
		return nil, fmt.Errorf("read delivery jobs: %w", err)
	}
	out.QueueWaitP50Sec, out.QueueWaitP95Sec, out.QueueWaitP99Sec, out.DueToSentP95Sec = p50, p95, p99, s95
	if d > 0 {
		out.SendsPerSecond = float64(out.SentJobs) / d.Seconds()
	}
	// pg_stat_statements is only in the bench database. Without it, the claim share stays 0.
	var calls, claimTotal, claimMax, total float64
	if err := db.QueryRowContext(ctx, claimSQL).Scan(&calls, &claimTotal, &claimMax, &total); err == nil && total > 0 {
		out.ClaimMaxMs = claimMax
		out.ClaimTotalShare = claimTotal / total
		if calls > 0 {
			out.ClaimMeanMs = claimTotal / calls
		}
	}
	return out, nil
}
