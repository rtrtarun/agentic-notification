//go:build integration

package callbacks

import (
	"bytes"
	"context"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"github.com/agentpulse/notification-service/pkg/db/dbtest"
	"github.com/agentpulse/notification-service/pkg/delivery"
)

// TestPostgresDispatcherPostsACallbackWithTheSameBodyAndAFreshSignature runs the real
// dispatcher over the PostgreSQL queue: a 503 then a 200 gives two attempts with one body,
// different timestamps and signatures, both valid. The console's queue views never see the job.
// It uses an isolated database because the dispatcher claims jobs across tenants.
func TestPostgresDispatcherPostsACallbackWithTheSameBodyAndAFreshSignature(t *testing.T) {
	conn := dbtest.OpenIsolated(t)
	ctx := context.Background()
	a := newApp(t, 503, 200)
	signer, err := NewSigner(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	urls := NewPostgresStore(conn)
	policy := Policy{AllowedHosts: []string{"127.0.0.1"}, AllowInsecure: true}
	if err := urls.Put(ctx, "acme", a.srv.URL+"/hook"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	sender := NewSender(urls, policy, signer, delivery.NewGuardedClient(false, 5*time.Second)).WithClock(func() time.Time { return now })
	queue := delivery.NewPostgresStore(conn)
	logs := &bytes.Buffer{}
	d := delivery.NewDispatcher(queue, delivery.Targets{}, nil, slog.New(slog.NewTextHandler(logs, nil))).
		WithClock(func() time.Time { return now }).
		WithRecipients(noRecipients{}).
		WithJobSender(delivery.ChannelCallback, sender).
		WithMaxAttempts(delivery.ChannelCallback, MaxAttempts)

	j := job("cb-" + delivery.NewJobID())
	j.NextAttemptAt, j.CreatedAt, j.UpdatedAt = now.Add(-time.Minute), now, now
	if ok, err := queue.Enqueue(ctx, j); err != nil || !ok {
		t.Fatalf("enqueue = %v, %v", ok, err)
	}
	if ok, _ := queue.Enqueue(ctx, j); ok {
		t.Fatal("the same callbackId must not be queued twice")
	}
	if list, _ := queue.List(ctx, 10); len(list) != 0 {
		t.Fatalf("the console list shows a callback job: %+v", list)
	}
	if counts, _ := queue.Counts(ctx); len(counts) != 0 {
		t.Fatalf("the console counts include a callback job: %v", counts)
	}
	if claimed, _ := queue.Claim(ctx, now, time.Minute, 10); len(claimed) != 0 {
		t.Fatalf("the console claim returned a callback job: %+v", claimed)
	}

	if n, err := d.RunOnce(ctx); err != nil || n != 1 {
		t.Fatalf("first pass = %d, %v", n, err)
	}
	now = now.Add(time.Minute)
	if n, err := d.RunOnce(ctx); err != nil || n != 1 {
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
		t.Fatal("each attempt must carry a fresh timestamp and signature")
	}
	for _, r := range got {
		ts, _ := strconv.ParseInt(r.timestamp, 10, 64)
		if !signer.Verify(ts, r.body, r.signature) {
			t.Fatalf("signature does not verify: %+v", r)
		}
	}
	var status string
	var attempts int
	if err := conn.QueryRowContext(ctx, `SELECT status, attempts FROM delivery_jobs WHERE event_id = $1`, j.EventID).Scan(&status, &attempts); err != nil {
		t.Fatal(err)
	}
	if status != "sent" || attempts != 2 {
		t.Fatalf("job is %s after %d attempts, want sent after 2", status, attempts)
	}
}
