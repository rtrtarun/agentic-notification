package callbacks

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/delivery"
)

const (
	testSecret = "a-callback-secret-of-at-least-32-bytes!"
	testBody   = `{"callbackId":"cb-0123456789abcdef0123456789abcdef","tenantId":"acme","userId":"u1","action":"snooze"}`
)

var testNow = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

// app is a fake receiving app: it records every request and answers from a script.
type app struct {
	mu     sync.Mutex
	status []int // answers in order; the last one repeats
	got    []received
	srv    *httptest.Server
}

type received struct {
	body      []byte
	timestamp string
	signature string
	typ       string
	path      string
}

func newApp(t *testing.T, status ...int) *app {
	t.Helper()
	a := &app{status: status}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.got = append(a.got, received{b, r.Header.Get(TimestampHeader), r.Header.Get(SignatureHeader), r.Header.Get("Content-Type"), r.URL.Path})
		code := a.status[len(a.got)-1]
		if len(a.got) > len(a.status) {
			code = a.status[len(a.status)-1]
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *app) requests() []received {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]received(nil), a.got...)
}

func newTestSender(t *testing.T, a *app, now *time.Time) (*Sender, *MemoryStore, *Signer) {
	t.Helper()
	signer, err := NewSigner(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore()
	policy := Policy{AllowedHosts: []string{"127.0.0.1"}, AllowInsecure: true}
	if a != nil {
		if err := store.Put(context.Background(), "acme", a.srv.URL+"/api/v1/webhooks/agentpulse?token=SECRETQUERY"); err != nil {
			t.Fatal(err)
		}
	}
	s := NewSender(store, policy, signer, delivery.NewGuardedClient(false, time.Second)).
		WithClock(func() time.Time { return *now })
	return s, store, signer
}

func job(id string) delivery.Job {
	return delivery.Job{
		ID: "job-" + id, EventID: id, Channel: delivery.ChannelCallback, Title: "snooze", Message: testBody,
		Status: delivery.StatusPending, TenantID: "acme", RecipientID: "u1", NextAttemptAt: testNow, CreatedAt: testNow, UpdatedAt: testNow,
	}
}

func TestSenderPostsTheStoredBodySignedWithTheCurrentTime(t *testing.T) {
	a := newApp(t, 200)
	now := testNow
	s, _, signer := newTestSender(t, a, &now)
	if err := s.Send(context.Background(), job("cb-1")); err != nil {
		t.Fatalf("Send = %v", err)
	}
	got := a.requests()
	if len(got) != 1 {
		t.Fatalf("%d requests", len(got))
	}
	r := got[0]
	if string(r.body) != testBody || r.typ != "application/json" || r.path != "/api/v1/webhooks/agentpulse" {
		t.Fatalf("request = %+v", r)
	}
	ts, err := strconv.ParseInt(r.timestamp, 10, 64)
	if err != nil || ts != testNow.Unix() {
		t.Fatalf("timestamp = %q", r.timestamp)
	}
	if !signer.Verify(ts, r.body, r.signature) {
		t.Fatalf("signature %q does not verify", r.signature)
	}
}

func TestSenderOutcomeMapping(t *testing.T) {
	cases := []struct {
		status    int
		ok        bool
		permanent bool
	}{
		{200, true, false}, {201, true, false}, {204, true, false}, {299, true, false},
		{408, false, false}, {429, false, false}, {500, false, false}, {502, false, false}, {503, false, false}, {504, false, false},
		{400, false, true}, {401, false, true}, {403, false, true}, {404, false, true}, {409, false, true}, {410, false, true}, {422, false, true},
		{301, false, true}, {302, false, true}, // redirects are never followed
	}
	for _, c := range cases {
		t.Run(strconv.Itoa(c.status), func(t *testing.T) {
			a := newApp(t, c.status)
			now := testNow
			s, _, _ := newTestSender(t, a, &now)
			err := s.Send(context.Background(), job("cb-1"))
			switch {
			case c.ok && err != nil:
				t.Fatalf("Send = %v", err)
			case !c.ok && err == nil:
				t.Fatal("expected an error")
			case !c.ok && errors.Is(err, delivery.ErrPermanent) != c.permanent:
				t.Fatalf("permanent = %v, want %v (%v)", errors.Is(err, delivery.ErrPermanent), c.permanent, err)
			}
			if len(a.requests()) != 1 {
				t.Fatalf("a redirect or retry was followed: %d requests", len(a.requests()))
			}
		})
	}
}

func TestSenderNoURLIsRetriedNotPermanent(t *testing.T) {
	now := testNow
	s, _, _ := newTestSender(t, nil, &now)
	err := s.Send(context.Background(), job("cb-1"))
	if err == nil || errors.Is(err, delivery.ErrPermanent) {
		t.Fatalf("Send = %v, want a retryable error", err)
	}
}

func TestSenderPicksUpAURLChangedAfterTheJobWasQueued(t *testing.T) {
	old, fresh := newApp(t, 200), newApp(t, 200)
	now := testNow
	s, store, _ := newTestSender(t, old, &now)
	if err := store.Put(context.Background(), "acme", fresh.srv.URL+"/new"); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), job("cb-1")); err != nil {
		t.Fatal(err)
	}
	if len(old.requests()) != 0 || len(fresh.requests()) != 1 {
		t.Fatal("the callback must go to the URL set when it is sent")
	}
}

func TestSenderRefusesTheDefaultTenant(t *testing.T) {
	a := newApp(t, 200)
	now := testNow
	s, _, _ := newTestSender(t, a, &now)
	j := job("cb-1")
	j.TenantID = ""
	if err := s.Send(context.Background(), j); !errors.Is(err, delivery.ErrPermanent) {
		t.Fatalf("Send = %v", err)
	}
	j.TenantID = "default"
	if err := s.Send(context.Background(), j); !errors.Is(err, delivery.ErrPermanent) {
		t.Fatalf("Send = %v", err)
	}
	if len(a.requests()) != 0 {
		t.Fatal("nothing may be posted for the default tenant")
	}
}

func TestSenderStopsWhenTheHostIsNoLongerAllowed(t *testing.T) {
	a := newApp(t, 200)
	now := testNow
	s, _, _ := newTestSender(t, a, &now)
	s.policy = Policy{AllowedHosts: []string{"taskify.example.com"}, AllowInsecure: true}
	err := s.Send(context.Background(), job("cb-1"))
	if !errors.Is(err, delivery.ErrPermanent) || len(a.requests()) != 0 {
		t.Fatalf("Send = %v, %d requests", err, len(a.requests()))
	}
}

func TestSenderErrorsNeverCarryTheURLBodyOrSignature(t *testing.T) {
	a := newApp(t, 200)
	now := testNow
	s, _, signer := newTestSender(t, a, &now)
	a.srv.Close() // connection refused: the transport error would normally quote the URL
	err := s.Send(context.Background(), job("cb-1"))
	if err == nil {
		t.Fatal("expected a network error")
	}
	sig := signer.Sign(testNow.Unix(), []byte(testBody))
	for _, secret := range []string{"/api/v1/webhooks", "SECRETQUERY", "token=", "callbackId", sig, testSecret} {
		if strings.Contains(err.Error(), secret) || strings.Contains(delivery.RedactError(err), secret) {
			t.Fatalf("error leaks %q: %v", secret, err)
		}
	}
	if errors.Is(err, delivery.ErrPermanent) {
		t.Fatal("a network error is retried")
	}
}

func TestSenderRefusesPrivateAddressesWhenConnecting(t *testing.T) {
	a := newApp(t, 200) // listens on 127.0.0.1
	signer, _ := NewSigner(testSecret)
	store := NewMemoryStore()
	_ = store.Put(context.Background(), "acme", a.srv.URL+"/hook")
	// The allow-list passes (an operator allowed the name), but the address check at connect
	// time refuses loopback: a host that resolves inside the network is not reachable.
	s := NewSender(store, Policy{AllowedHosts: []string{"127.0.0.1"}, AllowInsecure: true}, signer, delivery.NewGuardedClient(true, time.Second))
	err := s.Send(context.Background(), job("cb-1"))
	if !errors.Is(err, delivery.ErrPermanent) {
		t.Fatalf("Send = %v, want a permanent blocked-address failure", err)
	}
	if len(a.requests()) != 0 {
		t.Fatal("a blocked address must never be contacted")
	}
}

// TestDispatcherRetriesWithTheSameBodyAndAFreshSignature runs the real dispatcher over the
// memory queue: a 503 then a 200 gives two attempts with one body, two timestamps, two
// signatures, and both verify.
func TestDispatcherRetriesWithTheSameBodyAndAFreshSignature(t *testing.T) {
	a := newApp(t, 503, 200)
	now := testNow
	s, _, signer := newTestSender(t, a, &now)
	queue := delivery.NewMemoryStore()
	logs := &bytes.Buffer{}
	d := delivery.NewDispatcher(queue, delivery.Targets{}, nil, slog.New(slog.NewTextHandler(logs, nil))).
		WithClock(func() time.Time { return now }).
		WithRecipients(noRecipients{}).
		WithJobSender(delivery.ChannelCallback, s).
		WithMaxAttempts(delivery.ChannelCallback, MaxAttempts)
	if ok, err := queue.Enqueue(context.Background(), job("cb-1")); err != nil || !ok {
		t.Fatalf("enqueue = %v, %v", ok, err)
	}
	if ok, _ := queue.Enqueue(context.Background(), job("cb-1")); ok {
		t.Fatal("the same callbackId must not be queued twice")
	}

	if n, err := d.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("first pass = %d, %v", n, err)
	}
	now = now.Add(time.Minute) // past the 30 second backoff
	if n, err := d.RunOnce(context.Background()); err != nil || n != 1 {
		t.Fatalf("second pass = %d, %v", n, err)
	}
	got := a.requests()
	if len(got) != 2 {
		t.Fatalf("%d attempts, want 2", len(got))
	}
	if !bytes.Equal(got[0].body, got[1].body) || string(got[0].body) != testBody {
		t.Fatal("the body must be identical on every attempt")
	}
	if got[0].timestamp == got[1].timestamp || got[0].signature == got[1].signature {
		t.Fatal("each attempt must be signed again with a fresh timestamp")
	}
	for _, r := range got {
		ts, _ := strconv.ParseInt(r.timestamp, 10, 64)
		if !signer.Verify(ts, r.body, r.signature) {
			t.Fatalf("attempt signature does not verify: %+v", r)
		}
	}
	for _, secret := range []string{"/api/v1/webhooks", "SECRETQUERY", got[0].signature, got[1].signature, testSecret, "callbackId"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("the log leaks %q:\n%s", secret, logs.String())
		}
	}
}

func TestDispatcherKillsACallbackAfterTwelveAttempts(t *testing.T) {
	a := newApp(t, 503)
	now := testNow
	s, _, _ := newTestSender(t, a, &now)
	queue := delivery.NewMemoryStore()
	var dead []delivery.Job
	d := delivery.NewDispatcher(queue, delivery.Targets{}, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithClock(func() time.Time { return now }).
		WithRecipients(noRecipients{}).
		WithJobSender(delivery.ChannelCallback, s).
		WithMaxAttempts(delivery.ChannelCallback, MaxAttempts).
		WithDeadLetterHook(func(j delivery.Job, _ error) { dead = append(dead, j) })
	_, _ = queue.Enqueue(context.Background(), job("cb-1"))
	for i := 1; i <= MaxAttempts; i++ {
		if n, _ := d.RunOnce(context.Background()); n != 1 {
			t.Fatalf("attempt %d handled %d jobs", i, n)
		}
		if i < MaxAttempts {
			now = now.Add(time.Hour + time.Minute) // always past the backoff
		}
	}
	if len(a.requests()) != MaxAttempts || len(dead) != 1 || dead[0].Attempts != MaxAttempts {
		t.Fatalf("%d attempts, %d dead (%+v)", len(a.requests()), len(dead), dead)
	}
	now = now.Add(24 * time.Hour)
	if n, _ := d.RunOnce(context.Background()); n != 0 {
		t.Fatal("a dead callback must not be claimed again")
	}
}

// noRecipients stands in for the contact directory; a callback must never consult it.
type noRecipients struct{}

func (noRecipients) Address(context.Context, string, string, string) (string, error) {
	return "", errors.New("the callback sender must not look up a contact")
}

func TestSenderBlockedAddressIsPermanent(t *testing.T) {
	a := newApp(t, 200) // listens on loopback, which the guarded client refuses
	signer, err := NewSigner(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore()
	if err := store.Put(context.Background(), "acme", a.srv.URL+"/hook"); err != nil {
		t.Fatal(err)
	}
	policy := Policy{AllowedHosts: []string{"127.0.0.1"}, AllowInsecure: true}
	s := NewSender(store, policy, signer, delivery.NewGuardedClient(true, time.Second))
	err = s.Send(context.Background(), job("cb-1"))
	if !errors.Is(err, delivery.ErrPermanent) {
		t.Fatalf("Send = %v, want a permanent failure", err)
	}
	if strings.Contains(err.Error(), a.srv.URL) || len(a.requests()) != 0 {
		t.Fatalf("the request must not reach the app and the error must not hold the url: %v", err)
	}
}

func TestSenderNetworkErrorStaysRetryable(t *testing.T) {
	a := newApp(t, 200)
	now := testNow
	s, _, _ := newTestSender(t, a, &now)
	a.srv.Close() // connection refused: a genuine transient error
	err := s.Send(context.Background(), job("cb-1"))
	if err == nil || errors.Is(err, delivery.ErrPermanent) {
		t.Fatalf("Send = %v, want a retryable error", err)
	}
}
