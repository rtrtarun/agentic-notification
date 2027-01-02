// Command loadgen is the benchmark tool of milestone 48a. "loadgen run" sends an open-model
// load to one or more targets and writes a JSON report. "loadgen sink" runs a small SMTP server
// with a set delay. See README.md.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	_ "github.com/lib/pq"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	args := os.Args[1:]
	cmd := "run"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "run":
		err = runCmd(ctx, args, os.Stdout)
	case "sink":
		err = sinkCmd(ctx, args)
	default:
		err = fmt.Errorf("unknown command %q: use run or sink", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadgen:", err)
		os.Exit(1)
	}
}

func sinkCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sink", flag.ContinueOnError)
	addr := fs.String("listen", ":2525", "address to listen on")
	delay := fs.Duration("delay", 100*time.Millisecond, "delay before each message is accepted")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	s := &sink{delay: *delay}
	s.serve(ctx, ln)
	fmt.Fprintf(os.Stderr, "sink stopped after %d messages\n", s.accepted.Load())
	return nil
}

func runCmd(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	targets := fs.String("targets", "http://localhost:8080", "comma-separated base URLs, used round-robin")
	rate := fs.Float64("rate", 20, "arrivals per second")
	dur := fs.Duration("duration", time.Minute, "length of the load")
	critical := fs.Float64("critical", 0.05, "share of critical events")
	standard := fs.Float64("standard", 0.6, "share of standard events; the rest is background")
	apiShare := fs.Float64("api-share", 0.3, "share sent to /api/events; the rest are signed webhooks")
	apiKey := fs.String("api-key", os.Getenv("LOADGEN_API_KEY"), "API key (or LOADGEN_API_KEY)")
	secret := fs.String("webhook-secret", os.Getenv("LOADGEN_WEBHOOK_SECRET"), "GitHub webhook secret (or LOADGEN_WEBHOOK_SECRET)")
	dbURL := fs.String("database-url", os.Getenv("LOADGEN_DATABASE_URL"), "PostgreSQL URL to read the result (or LOADGEN_DATABASE_URL)")
	settle := fs.Duration("settle", 30*time.Second, "wait after the load, so the queue drains")
	lease := fs.Duration("lease", 2*time.Minute, "lease length of the service (for the queue wait)")
	seed := fs.Int64("seed", 1, "seed of the class draw")
	allowRemote := fs.Bool("allow-remote", false, "allow targets that are not local or private (owner only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var list []string
	for _, t := range strings.Split(*targets, ",") {
		t = strings.TrimRight(strings.TrimSpace(t), "/")
		if t == "" {
			continue
		}
		if err := checkTarget(t, *allowRemote); err != nil {
			return err
		}
		list = append(list, t)
	}
	if len(list) == 0 {
		return fmt.Errorf("no target given")
	}
	m := mix{critical: *critical, standard: *standard, apiShare: *apiShare}
	if err := m.validate(); err != nil {
		return err
	}
	if *rate <= 0 || *dur <= 0 {
		return fmt.Errorf("rate and duration must be more than 0")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	rec := newRecorder()
	start := time.Now()
	sent := generate(ctx, client, list, m, *rate, *dur, *apiKey, *secret, *seed, start, rec)
	rep := buildReport(*rate, *dur, list, sent, rec)
	if *dbURL != "" {
		sleepCtx(ctx, *settle)
		db, err := sql.Open("postgres", *dbURL)
		if err != nil {
			return fmt.Errorf("open database: %w", err)
		}
		defer db.Close()
		rep.Database, err = readDatabase(ctx, db, start, *dur+*settle, *lease)
		if err != nil {
			rep.Problems = append(rep.Problems, err.Error())
		}
	}
	rep.check()
	if err := rep.write(out); err != nil {
		return err
	}
	if len(rep.Problems) > 0 {
		return fmt.Errorf("the run has %d problem(s); see the report", len(rep.Problems))
	}
	return nil
}

// generate sends the load and returns the number of arrivals.
func generate(ctx context.Context, client *http.Client, targets []string, m mix, rate float64,
	dur time.Duration, apiKey, secret string, seed int64, start time.Time, rec *recorder) int {
	draw := newDraw(seed)
	// The draws are made in the scheduler order, before the goroutines start.
	type plan struct {
		class  string
		viaAPI bool
	}
	total := int(rate * dur.Seconds())
	plans := make([]plan, total+16)
	for i := range plans {
		plans[i] = plan{m.pickClass(draw()), draw() < m.apiShare}
	}
	runID := fmt.Sprintf("%d", start.UnixNano())
	return runOpen(ctx, rate, dur, time.Now, sleepCtx, func(seq int) {
		p := plans[seq]
		target := targets[seq%len(targets)]
		req, err := buildRequest(target, runID, seq, p.class, p.viaAPI, apiKey, secret)
		if err != nil {
			rec.add(p.class, target, 0, 0, err)
			return
		}
		t0 := time.Now()
		resp, err := client.Do(req.WithContext(ctx))
		d := time.Since(t0)
		if err != nil {
			rec.add(p.class, target, 0, d, err)
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		rec.add(p.class, target, resp.StatusCode, d, nil)
	})
}
