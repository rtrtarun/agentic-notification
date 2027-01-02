package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckTarget(t *testing.T) {
	cases := []struct {
		url    string
		remote bool
		ok     bool
	}{
		{"http://localhost:8080", false, true},
		{"http://127.0.0.1:8080", false, true},
		{"http://go-1:8080", false, true},
		{"http://10.1.2.3", false, true},
		{"http://192.168.1.5", false, true},
		{"https://api.example.com", false, false},
		{"http://8.8.8.8", false, false},
		{"https://api.example.com", true, true},
		{"ftp://localhost", false, false},
		{"not a url", false, false},
	}
	for _, c := range cases {
		if err := checkTarget(c.url, c.remote); (err == nil) != c.ok {
			t.Errorf("checkTarget(%q, %v) = %v, want ok=%v", c.url, c.remote, err, c.ok)
		}
	}
}

func TestPercentiles(t *testing.T) {
	var s []time.Duration
	for i := 1; i <= 100; i++ {
		s = append(s, time.Duration(i)*time.Millisecond)
	}
	p := summarize(s)
	if p.Count != 100 || p.P50 != 50 || p.P95 != 95 || p.P99 != 99 || p.Max != 100 {
		t.Fatalf("got %+v", p)
	}
	if z := summarize(nil); z.Count != 0 || z.P99 != 0 {
		t.Fatalf("empty: %+v", z)
	}
}

func TestRunOpenIsOpenAndAccurate(t *testing.T) {
	// A fake clock: sleeping moves the time. A slow call must not delay later arrivals.
	var clock atomic.Int64
	base := time.Unix(1000, 0)
	now := func() time.Time { return base.Add(time.Duration(clock.Load())) }
	sleep := func(_ context.Context, d time.Duration) { clock.Add(int64(d)) }
	var arrivals []time.Duration
	block := make(chan struct{})
	n := runOpen(context.Background(), 10, time.Second, now, sleep, func(seq int) {
		if seq == 0 {
			<-block // the first call is slow
		}
		if seq == 5 {
			close(block)
		}
		_ = seq
	})
	_ = arrivals
	if n != 10 {
		t.Fatalf("arrivals = %d, want 10", n)
	}
	if got := time.Duration(clock.Load()); got != 900*time.Millisecond {
		t.Fatalf("last arrival at %v, want 900ms", got)
	}
	if runOpen(context.Background(), 0, time.Second, now, sleep, func(int) {}) != 0 {
		t.Fatal("rate 0 must send nothing")
	}
}

func TestRunOpenStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n := runOpen(ctx, 100, time.Second, time.Now, sleepCtx, func(int) {}); n > 1 {
		t.Fatalf("got %d arrivals after cancel", n)
	}
}

func TestMix(t *testing.T) {
	m := mix{critical: 0.1, standard: 0.5}
	for draw, want := range map[float64]string{0.05: classCritical, 0.2: classStandard, 0.7: classBackground} {
		if got := m.pickClass(draw); got != want {
			t.Errorf("pickClass(%v) = %s, want %s", draw, got, want)
		}
	}
	if (mix{critical: 0.6, standard: 0.6}).validate() == nil || (mix{apiShare: 2}).validate() == nil || (mix{critical: -1}).validate() == nil {
		t.Fatal("bad mixes must be refused")
	}
	if m.validate() != nil {
		t.Fatal("good mix refused")
	}
	d1, d2 := newDraw(7), newDraw(7)
	if d1() != d2() {
		t.Fatal("same seed must give the same draws")
	}
}

func TestBuildRequest(t *testing.T) {
	req, err := buildRequest("http://x", "r1", 3, classCritical, false, "k", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if req.URL.Path != "/webhooks/github" || req.Header.Get("X-GitHub-Event") != "security_advisory" {
		t.Fatalf("webhook request wrong: %v", req.Header)
	}
	if !strings.HasPrefix(req.Header.Get("X-Hub-Signature-256"), "sha256=") || req.Header.Get("X-GitHub-Delivery") != "lg-r1-3" {
		t.Fatalf("headers wrong: %v", req.Header)
	}
	req, err = buildRequest("http://x", "r1", 4, classStandard, true, "k", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if req.URL.Path != "/api/events" || req.Header.Get("X-API-Key") != "k" {
		t.Fatalf("api request wrong: %v", req.Header)
	}
	if _, err := buildRequest("http://x\x7f", "r", 1, classCritical, true, "", ""); err == nil {
		t.Fatal("bad URL must fail")
	}
	if _, err := buildRequest("http://x\x7f", "r", 1, classCritical, false, "", ""); err == nil {
		t.Fatal("bad URL must fail")
	}
	// A known HMAC value.
	if got := sign("", []byte("")); got != "sha256=b613679a0814d9ec772f95d778c35fc5ff1697c493715653c6c712144292c5ad" {
		t.Fatalf("sign = %s", got)
	}
}

func TestSinkAcceptsMailAfterDelay(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &sink{delay: 50 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.serve(ctx, ln); close(done) }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c)
	expect := func(code string) {
		line, err := r.ReadString('\n')
		if err != nil || !strings.HasPrefix(line, code) {
			t.Fatalf("want %s, got %q (%v)", code, line, err)
		}
	}
	send := func(l string) { c.Write([]byte(l + "\r\n")) }
	expect("220")
	send("EHLO x")
	expect("250")
	send("MAIL FROM:<a@b>")
	expect("250")
	send("RCPT TO:<c@d>")
	expect("250")
	send("DATA")
	expect("354")
	t0 := time.Now()
	send("Subject: hi\r\n\r\nbody\r\n.")
	expect("250")
	if time.Since(t0) < 40*time.Millisecond {
		t.Fatal("the sink did not wait")
	}
	send("VRFY x")
	expect("502")
	send("QUIT")
	expect("221")
	c.Close()
	cancel()
	<-done
	if s.accepted.Load() != 1 {
		t.Fatalf("accepted = %d", s.accepted.Load())
	}
}

func TestReportAndChecks(t *testing.T) {
	rec := newRecorder()
	rec.add(classCritical, "a", 202, 5*time.Millisecond, nil)
	rec.add(classStandard, "b", 500, 9*time.Millisecond, nil)
	rec.add(classStandard, "b", 0, 0, context.DeadlineExceeded)
	rep := buildReport(10, time.Second, []string{"a", "b"}, 3, rec)
	rep.Database = &DBReport{CriticalQueueRows: 2}
	rep.check()
	if len(rep.Problems) != 3 {
		t.Fatalf("problems = %v", rep.Problems)
	}
	var buf bytes.Buffer
	if err := rep.write(&buf); err != nil {
		t.Fatal(err)
	}
	var back Report
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil || back.Latency[classCritical].Count != 1 || back.PerTarget["b"] != 2 {
		t.Fatalf("report round trip: %v %+v", err, back)
	}
	ok := Report{Status: map[int]int{202: 5}}
	ok.check()
	if len(ok.Problems) != 0 {
		t.Fatalf("clean report has problems: %v", ok.Problems)
	}
}

func TestRunCmdAgainstFakeTarget(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	var out bytes.Buffer
	err := runCmd(context.Background(), []string{"-targets", srv.URL, "-rate", "50", "-duration", "200ms", "-api-key", "k", "-webhook-secret", "s"}, &out)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	var rep Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || rep.Sent < 8 || int(hits.Load()) != rep.Sent {
		t.Fatalf("report %+v err %v hits %d", rep, err, hits.Load())
	}
	for _, bad := range [][]string{
		{"-targets", "https://api.example.com"},
		{"-targets", ""},
		{"-critical", "2"},
		{"-rate", "0"},
		{"-nope"},
	} {
		if runCmd(context.Background(), bad, &out) == nil {
			t.Errorf("args %v must fail", bad)
		}
	}
	if err := runCmd(context.Background(), []string{"-targets", "http://127.0.0.1:1", "-rate", "20", "-duration", "100ms"}, &out); err == nil {
		t.Error("a run with transport errors must fail")
	}
}

func TestSinkCmd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := sinkCmd(ctx, []string{"-listen", "127.0.0.1:0", "-delay", "1ms"}); err != nil {
		t.Fatal(err)
	}
	if sinkCmd(context.Background(), []string{"-listen", "bad address"}) == nil {
		t.Fatal("a bad address must fail")
	}
	if sinkCmd(context.Background(), []string{"-nope"}) == nil {
		t.Fatal("a bad flag must fail")
	}
}
